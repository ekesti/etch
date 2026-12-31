package rt

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/capwarn"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/motion"
	"ekesti.dev/etch/sys/transfer"
)

type encoderSpanFrame struct {
	spanIdx          int32
	prevSpan         uint32
	hasBounds        bool
	bounds           geom.RectF
	hasLocalBounds   bool
	localBoundsExact bool
	localBounds      geom.RectF
	localBaseXF      uint16
	opKind           scene.LayerOpKind
	exportOp         scene.LayerOp
}

type clipMetaEntry struct {
	axisRect   bool
	xfIdx      uint16
	dynXFDepth int
	rect       [4]float32 // local-space rect at xfIdx (when axisRect == true)
	parentIdx  int32
	parentMeta int
}

// Encoder encodes GPUScene primitives, transforms, clips, hit regions, pointer-free
// ChannelBinds, accessibility nodes, and viewports directly into a SceneStore-backed
// SceneTxn (via BeginScene), using zero heap allocations once capacities warm up.
type Encoder struct {
	txn *SceneTxn
	seg *segPayload

	snapGen          uint64
	scale            float32
	curTransform     uint16
	curClip          int32
	curSpan          uint32
	dynamicXFDepth   int
	dynamicClipDepth int
	xfStack          []uint16
	clipStack        []int32
	clipMeta         []clipMetaEntry
	spanStack        []encoderSpanFrame
	metricMap        map[scene.GlyphMetric]uint16
	curveTable       *scene.CurveTable

	// Fallback read-only shared transforms/clips used in incremental (no-shared-table) mode.
	readXFs   []scene.TransformGPU
	readClips []scene.ClipNode

	leafActive       bool
	leafXFDepth      int
	leafClipDepth    int
	leafClipMetaBase int
	leafTxnXFBase    int
	leafTxnClipBase  int
}

// NewEncoder allocates a reusable Encoder for L2 frame building.
func NewEncoder() *Encoder {
	return &Encoder{
		xfStack:   make([]uint16, 0, 16),
		clipStack: make([]int32, 0, 16),
		spanStack: make([]encoderSpanFrame, 0, 16),
	}
}

func (e *Encoder) active() bool { return e != nil && e.txn != nil && e.seg != nil }

func (e *Encoder) resetStacks() {
	e.curTransform, e.curClip, e.curSpan, e.dynamicXFDepth, e.dynamicClipDepth = 0, scene.ClipNone, 0, 0, 0
	e.leafActive, e.leafXFDepth, e.leafClipDepth, e.leafClipMetaBase, e.leafTxnXFBase, e.leafTxnClipBase = false, 0, 0, 0, 0, 0
	e.xfStack, e.clipStack, e.clipMeta, e.spanStack, e.curveTable = e.xfStack[:0], e.clipStack[:0], e.clipMeta[:0], e.spanStack[:0], nil
	clear(e.metricMap)
}

// Scale returns the active device pixel scale factor (>= 1).
func (e *Encoder) Scale() float32 {
	if e != nil && e.scale > 0 {
		return e.scale
	}
	return 1
}

// transforms returns the active frame-global Transforms slice (from txn or store read-only view).
func (e *Encoder) transforms() []scene.TransformGPU {
	if e.txn == nil {
		return nil
	}
	if len(e.txn.Transforms) > 0 {
		return e.txn.Transforms
	}
	return e.readXFs
}

// clips returns the active frame-global Clips slice.
func (e *Encoder) clips() []scene.ClipNode {
	if e.txn == nil {
		return nil
	}
	if len(e.txn.Clips) > 0 {
		return e.txn.Clips
	}
	return e.readClips
}

// TransformAt returns the transform at idx if present.
func (e *Encoder) TransformAt(idx uint16) (scene.TransformGPU, bool) {
	if e != nil && e.txn != nil {
		if nRead := len(e.readXFs); nRead > 0 {
			if int(idx) < nRead {
				return e.readXFs[idx], true
			}
			if off := int(idx) - nRead; off >= 0 && off < len(e.txn.Transforms) {
				return e.txn.Transforms[off], true
			}
			return scene.TransformGPU{}, false
		}
		if int(idx) < len(e.txn.Transforms) {
			return e.txn.Transforms[idx], true
		}
	}
	return scene.TransformGPU{}, false
}

// ClipAt returns the clip node at idx if present.
func (e *Encoder) ClipAt(idx int32) (scene.ClipNode, bool) {
	if e != nil && e.txn != nil && idx >= 0 {
		if nRead := len(e.readClips); nRead > 0 {
			if int(idx) < nRead {
				return e.readClips[idx], true
			}
			if off := int(idx) - nRead; off >= 0 && off < len(e.txn.Clips) {
				return e.txn.Clips[off], true
			}
			return scene.ClipNode{}, false
		}
		if int(idx) < len(e.txn.Clips) {
			return e.txn.Clips[idx], true
		}
	}
	return scene.ClipNode{}, false
}

// TransformCount returns the number of transforms in the active frame table.
func (e *Encoder) TransformCount() int {
	if e == nil || e.txn == nil {
		return 0
	}
	return len(e.readXFs) + len(e.txn.Transforms)
}

// ClipCount returns the number of clips in the active frame table.
func (e *Encoder) ClipCount() int {
	if e == nil || e.txn == nil {
		return 0
	}
	return len(e.readClips) + len(e.txn.Clips)
}

// TransformStackDepth returns the active PushTransform nesting depth.
func (e *Encoder) TransformStackDepth() int {
	if e == nil {
		return 0
	}
	return len(e.xfStack)
}

// ClipStackDepth returns the active PushClipRect nesting depth.
func (e *Encoder) ClipStackDepth() int {
	if e == nil {
		return 0
	}
	return len(e.clipStack)
}

// ItemCount returns the number of items emitted into the active segment.
func (e *Encoder) ItemCount() int {
	if !e.active() {
		return 0
	}
	return len(e.seg.Items)
}

// ItemAt returns a pointer to item slot in the active segment, or nil.
func (e *Encoder) ItemAt(slot uint32) *scene.Item {
	if !e.active() || int(slot) >= len(e.seg.Items) {
		return nil
	}
	return &e.seg.Items[slot]
}

// TagDevItem records nodeID for item slot in dev metadata.
func (e *Encoder) TagDevItem(slot uint32, nodeID uint64) {
	if !e.active() {
		return
	}
	for uint32(len(e.seg.DevItemToNode)) <= slot {
		e.seg.DevItemToNode = append(e.seg.DevItemToNode, 0)
	}
	e.seg.DevItemToNode[slot] = nodeID
}

// TagDevItemRange records nodeID for every item in [start, ItemCount()).
func (e *Encoder) TagDevItemRange(start int, nodeID uint64) {
	if !e.active() || start >= len(e.seg.Items) {
		return
	}
	end := len(e.seg.Items)
	for len(e.seg.DevItemToNode) < end {
		e.seg.DevItemToNode = append(e.seg.DevItemToNode, 0)
	}
	for idx := start; idx < end; idx++ {
		e.seg.DevItemToNode[idx] = nodeID
	}
}

// AppendGradStop appends a gradient stop directly into the active segment
// and returns its local stop index.
func (e *Encoder) AppendGradStop(st scene.GradientStopGPU) uint32 {
	if !e.active() {
		return 0
	}
	idx := uint32(len(e.seg.GradStops))
	e.seg.GradStops = append(e.seg.GradStops, st)
	return idx
}

// GradStopCount returns the number of gradient stops currently encoded in the active segment.
func (e *Encoder) GradStopCount() uint32 {
	if !e.active() {
		return 0
	}
	return uint32(len(e.seg.GradStops))
}

// AppendBrush appends a gradient BrushGPU directly into the active segment
// and returns its 1-based brush ID (0 is reserved sentinel).
func (e *Encoder) AppendBrush(b scene.BrushGPU) scene.ParamID {
	if !e.active() {
		return 0
	}
	if e.seg.BrushStart == 0 {
		e.seg.BrushStart = 1
	}
	raw := uint64(e.seg.BrushStart) + uint64(len(e.seg.Brushes))
	if raw > math.MaxUint16 {
		capwarn.Hit(capwarn.Brushes)
		return 0
	}
	e.seg.Brushes = append(e.seg.Brushes, b)
	return scene.ParamID(raw)
}

// SetCurveTable attaches an external shared GPU curve table (such as View.svgCurveTbl)
// so calls to InternCurve/EmitCurve deduplicate geometry across segments and frames.
func (e *Encoder) SetCurveTable(tbl *scene.CurveTable) {
	if e != nil {
		e.curveTable = tbl
	}
}

// InternCurve interns a quadratic Bezier contour into the active shared CurveTable
// and returns (shapeID, bbox, shared, ok). Requires SetCurveTable.
func (e *Encoder) InternCurve(callerKey uint64, autoClose bool, build func(*scene.CurveBuilder)) (shapeID uint16, bbox [4]float32, shared bool, ok bool) {
	if !e.active() || build == nil || e.curveTable == nil {
		return 0, [4]float32{}, false, false
	}
	id, bb, ok := e.curveTable.Intern(callerKey, autoClose, build)
	return id, bb, true, ok
}

// EmitCurve emits a KindCurve item referencing a shape ID returned by InternCurve.
func (e *Encoder) EmitCurve(shapeID uint16, bbox [4]float32, shared bool, flags scene.ItemFlags, premulColor [4]float32) ItemHandle {
	return e.emitCurve(shapeID, bbox, shared, flags, premulColor, false)
}

func (e *Encoder) emitCurve(shapeID uint16, bbox [4]float32, shared bool, flags scene.ItemFlags, premulColor [4]float32, keepTransparent bool) ItemHandle {
	if !e.active() || shapeID == 0 || (!keepTransparent && premulColor[3] <= 0) {
		return ItemHandle{}
	}
	aux := uint8(0)
	if shared {
		aux = 1
	}
	return e.EmitItem(scene.KindCurve, 0, aux, scene.PackXFFlags(e.curTransform, flags),
		[4]float32{bbox[0], bbox[1], bbox[2] - bbox[0], bbox[3] - bbox[1]}, premulColor,
		[4]float32{math.Float32frombits(uint32(shapeID)), 0, 0, 0}, 0, bbox, scene.BucketUnified)
}

// ResolveGlyphMetric interns m into the active segment GlyphMetrics table.
func (e *Encoder) ResolveGlyphMetric(m scene.GlyphMetric) uint16 {
	if !e.active() {
		return 0
	}
	if e.metricMap == nil {
		e.metricMap = make(map[scene.GlyphMetric]uint16, 128)
	}
	if idx, ok := e.metricMap[m]; ok {
		return idx
	}
	if len(e.seg.GlyphMetrics) >= math.MaxUint16 {
		capwarn.Hit(capwarn.GlyphMetrics)
		return math.MaxUint16
	}
	idx := uint16(len(e.seg.GlyphMetrics))
	e.seg.GlyphMetrics = append(e.seg.GlyphMetrics, m)
	e.metricMap[m] = idx
	return idx
}

// AllocParam appends a dynamic GPU parameter slot and returns its 1-based ParamID.
func (e *Encoder) AllocParam(entry scene.ParamEntry) scene.ParamID {
	if !e.active() {
		return 0
	}
	if e.seg.ParamStart == 0 {
		e.seg.ParamStart = 1
	}
	raw := uint64(e.seg.ParamStart) + uint64(len(e.seg.Params))
	if raw > math.MaxUint16 {
		capwarn.Hit(capwarn.Params)
		return 0
	}
	e.seg.Params = append(e.seg.Params, entry)
	return scene.ParamID(raw)
}

// ParamAt returns a pointer to the ParamEntry at 1-based paramID in the active segment, or nil.
func (e *Encoder) ParamAt(pid scene.ParamID) *scene.ParamEntry {
	if !e.active() || pid == 0 || uint32(pid) < e.seg.ParamStart {
		return nil
	}
	idx := int(uint32(pid) - e.seg.ParamStart)
	if idx < 0 || idx >= len(e.seg.Params) {
		return nil
	}
	return &e.seg.Params[idx]
}

// SetItemParam binds a dynamic ParamID (with FlagParamColor) to a previously emitted item in the active segment.
func (e *Encoder) SetItemParam(slot uint32, paramID scene.ParamID) {
	if !e.active() || paramID == 0 || int(slot) >= len(e.seg.Items) {
		return
	}
	it := &e.seg.Items[slot]
	kind, _, aux := scene.UnpackItemKind(it.Kind)
	xf, fl := scene.UnpackXFFlags(it.XFFlags)
	it.Kind = scene.PackItemKind(kind, paramID, aux)
	it.XFFlags = scene.PackXFFlags(xf, fl|scene.FlagParamColor)
	e.seg.Bounds[slot].XFFlags = it.XFFlags
}

// AllocCustomBinding appends a CustomTexBinding slot and returns its 1-based index.
func (e *Encoder) AllocCustomBinding(bind scene.CustomTexBinding) uint16 {
	if !e.active() {
		return 0
	}
	if e.seg.CustomBindStart == 0 {
		e.seg.CustomBindStart = 1
	}
	raw := uint64(e.seg.CustomBindStart) + uint64(len(e.seg.CustomBindings))
	if raw > math.MaxUint16 {
		capwarn.Hit(capwarn.CustomBindings)
		return 0
	}
	e.seg.CustomBindings = append(e.seg.CustomBindings, bind)
	return uint16(raw)
}

// PushTransform2D appends a world-space 2D affine transform, pushes the previous index, and activates the new one.
func (e *Encoder) PushTransform2D(t scene.Transform2D, snapPixels bool) uint16 {
	if !e.active() {
		return 0
	}
	xf := scene.TransformGPUFrom2D(t, e.scale, snapPixels)
	return e.pushTransformWithNode(xf, TransformNode{Parent: 0, SnapPixels: snapPixels, Local2D: t})
}

// PushLocalTransform2D appends a parent-relative 2D affine TransformNode composed onto CurrentTransform.
func (e *Encoder) PushLocalTransform2D(local scene.Transform2D, snapPixels bool) uint16 {
	if !e.active() {
		return 0
	}
	parIdx := e.curTransform
	parGPU, ok := e.TransformAt(parIdx)
	if !ok {
		parGPU = scene.TransformGPUFrom2D(scene.IdentityTransform(), e.scale, false)
	}
	node := TransformNode{Parent: parIdx, SnapPixels: snapPixels, Local2D: local}
	xf := ComposeTransformGPU(parGPU, node, e.scale, snapPixels)
	return e.pushTransformWithNode(xf, node)
}

// PushLocalTransformMat4 appends a parent-relative 3D TransformNode composed onto CurrentTransform.
func (e *Encoder) PushLocalTransformMat4(m [16]float32, backfaceCull bool) uint16 {
	if !e.active() {
		return 0
	}
	parIdx := e.curTransform
	parGPU, ok := e.TransformAt(parIdx)
	if !ok {
		parGPU = scene.TransformGPUFrom2D(scene.IdentityTransform(), e.scale, false)
	}
	node := TransformNode{Parent: parIdx, Is3D: true, BackfaceCull: backfaceCull, LocalMat4: m}
	xf := ComposeTransformGPU(parGPU, node, e.scale, false)
	return e.pushTransformWithNode(xf, node)
}

func (e *Encoder) pushTransformWithNode(xf scene.TransformGPU, node TransformNode) uint16 {
	e.xfStack = append(e.xfStack, e.curTransform)
	total := len(e.readXFs) + len(e.txn.Transforms)
	if total > math.MaxUint16 {
		capwarn.Hit(capwarn.Transforms)
		return e.curTransform
	}
	idx := uint16(total)
	e.txn.Transforms = append(e.txn.Transforms, xf)
	e.txn.TransformNodes = append(e.txn.TransformNodes, node)
	e.curTransform = idx
	return idx
}

// PushDynamicScope marks nested emissions as having dynamic transform or dynamic clip ancestry.
func (e *Encoder) PushDynamicScope(dynXF, dynClip bool) {
	if e == nil {
		return
	}
	if dynXF {
		e.dynamicXFDepth++
	}
	if dynClip {
		e.dynamicClipDepth++
	}
}

// PopDynamicScope exits a dynamic transform/clip ancestry scope pushed via PushDynamicScope.
func (e *Encoder) PopDynamicScope(dynXF, dynClip bool) {
	if e == nil {
		return
	}
	if dynXF && e.dynamicXFDepth > 0 {
		e.dynamicXFDepth--
	}
	if dynClip && e.dynamicClipDepth > 0 {
		e.dynamicClipDepth--
	}
}

// PopTransform restores the previous transform index from PushTransform*.
func (e *Encoder) PopTransform() {
	n := len(e.xfStack)
	if n == 0 {
		e.curTransform = 0
		return
	}
	e.curTransform = e.xfStack[n-1]
	e.xfStack = e.xfStack[:n-1]
}

// CurrentTransform returns the active transform index.
func (e *Encoder) CurrentTransform() uint16 { return e.curTransform }

func isPixelAlignedClip(r [4]float32, scale, vpW, vpH float32) bool {
	if scale <= 0 {
		scale = 1
	}
	aligned := func(v float32) bool {
		pv := float64(v * scale)
		return math.Abs(pv-math.Round(pv)) < 1e-3
	}
	x0, y0, x1, y1 := r[0], r[1], r[0]+r[2], r[1]+r[3]
	x0OK := x0 <= 0 || aligned(x0)
	y0OK := y0 <= 0 || aligned(y0)
	x1OK := aligned(x1) || (vpW > 0 && float64(x1)*float64(scale) >= math.Round(float64(vpW)*float64(scale)))
	y1OK := aligned(y1) || (vpH > 0 && float64(y1)*float64(scale) >= math.Round(float64(vpH)*float64(scale)))
	return x0OK && y0OK && x1OK && y1OK
}

// PushClipRect appends a ClipNode parented to CurrentClip and activates it.
func (e *Encoder) PushClipRect(rect, radii [4]float32, flags uint32) int32 {
	if !e.active() {
		return scene.ClipNone
	}
	e.clipStack = append(e.clipStack, e.curClip)
	parent := e.curClip
	meta := clipMetaEntry{}
	if e.dynamicClipDepth == 0 && radii == [4]float32{} && flags == 0 {
		pMetaIdx := len(e.clipMeta) - 1
		r := rect
		parMeta := pMetaIdx
		if (!e.leafActive || pMetaIdx >= e.leafClipMetaBase) && pMetaIdx >= 0 && e.clipMeta[pMetaIdx].axisRect && e.clipMeta[pMetaIdx].xfIdx == e.curTransform && e.clipMeta[pMetaIdx].dynXFDepth == e.dynamicXFDepth {
			pr := e.clipMeta[pMetaIdx].rect
			x0, y0 := max(r[0], pr[0]), max(r[1], pr[1])
			x1, y1 := min(r[0]+r[2], pr[0]+pr[2]), min(r[1]+r[3], pr[1]+pr[3])
			r = [4]float32{x0, y0, max(x1-x0, 0), max(y1-y0, 0)}
			parent = e.clipMeta[pMetaIdx].parentIdx
			parMeta = e.clipMeta[pMetaIdx].parentMeta
		}
		rect = r
		if e.curTransform == 0 && e.dynamicXFDepth == 0 && parent == scene.ClipNone && isPixelAlignedClip(r, e.scale, e.txn.LayoutWidth, e.txn.LayoutHeight) {
			flags = uint32(scene.ClipFlagAxisRect)
			e.txn.SceneFlags |= scene.SceneFlagHasAxisRectClips
		}
		meta = clipMetaEntry{axisRect: true, xfIdx: e.curTransform, dynXFDepth: e.dynamicXFDepth, rect: r, parentIdx: parent, parentMeta: parMeta}
	}
	if radii == [4]float32{} && flags&uint32(scene.ClipFlagSquircle|scene.ClipFlagBevel) == 0 {
		flags |= uint32(scene.ClipFlagUniform)
	}
	e.clipMeta = append(e.clipMeta, meta)
	idx := int32(len(e.readClips) + len(e.txn.Clips))
	e.txn.Clips = append(e.txn.Clips, scene.ClipNode{Rect: rect, Radii: radii, ParentIdx: parent, XFIdx: uint32(e.curTransform), Flags: flags})
	e.curClip = idx
	return idx
}

// PopClip restores the previous clip index.
func (e *Encoder) PopClip() {
	n := len(e.clipStack)
	if n == 0 {
		e.curClip = scene.ClipNone
		e.clipMeta = e.clipMeta[:0]
		return
	}
	e.curClip = e.clipStack[n-1]
	e.clipStack = e.clipStack[:n-1]
	if m := len(e.clipMeta); m > 0 {
		e.clipMeta = e.clipMeta[:m-1]
	}
}

// CurrentClip returns the active clip index (-1 for unclipped).
func (e *Encoder) CurrentClip() int32 { return e.curClip }

// CurrentSpan returns the active span index (0 for root/inherited span).
func (e *Encoder) CurrentSpan() uint32 { return e.curSpan }

// LayerDepth returns the active PushLayer/PopLayer nesting depth.
func (e *Encoder) LayerDepth() int {
	if e == nil {
		return 0
	}
	return len(e.spanStack)
}

func (e *Encoder) spanPtr(spanID uint32) *scene.SpanDesc {
	idx := int(spanID) - int(e.seg.SpanStart)
	if idx >= 0 && idx < len(e.seg.Spans) {
		return &e.seg.Spans[idx]
	}
	return nil
}

// PushLayer opens a LayerOp + child SpanDesc for grouped effects, blends, masks, or exports.
func (e *Encoder) PushLayer(op scene.LayerOp) uint32 {
	if !e.active() {
		return 0
	}
	seg := e.seg
	if seg.SpanStart == 0 {
		seg.SpanStart = 1
	}
	seg.HasLayerOp = true
	nItems := uint32(len(seg.Items))
	if prev := e.spanPtr(e.curSpan); prev != nil && nItems >= prev.FirstItem {
		prev.ItemCount = nItems - prev.FirstItem
	}
	spanIdx := uint32(seg.SpanStart) + uint32(len(seg.Spans))
	opIdx := int32(-1)
	if op.Kind != scene.LayerOpExport {
		opIdx = int32(len(seg.LayerOps))
		op.SpanIdx = spanIdx
		seg.LayerOps = append(seg.LayerOps, op)
	}
	seg.Spans = append(seg.Spans, scene.SpanDesc{FirstItem: nItems, LayerOpIdx: opIdx, DepthBiasPassA: true, Bounds: op.Bounds})
	hasInitBounds := op.Bounds.W > 0 && op.Bounds.H > 0
	e.spanStack = append(e.spanStack, encoderSpanFrame{
		spanIdx:          int32(spanIdx),
		prevSpan:         e.curSpan,
		hasBounds:        hasInitBounds,
		bounds:           op.Bounds,
		localBoundsExact: !hasInitBounds,
		localBaseXF:      e.curTransform,
		opKind:           op.Kind,
		exportOp:         op,
	})
	e.curSpan = spanIdx
	return spanIdx
}

// LastLayerOpIdx returns the index of the most recently appended LayerOp (-1 if none).
func (e *Encoder) LastLayerOpIdx() int32 {
	if !e.active() {
		return -1
	}
	return int32(len(e.seg.LayerOps)) - 1
}

// PopLayer seals the active span, propagates nested layer bounds, appends the closing LayerOp, and opens a continuation span.
func (e *Encoder) PopLayer() {
	if !e.active() || len(e.spanStack) == 0 {
		return
	}
	seg := e.seg
	nItems := uint32(len(seg.Items))
	top := e.spanStack[len(e.spanStack)-1]
	e.spanStack = e.spanStack[:len(e.spanStack)-1]
	if cur := e.spanPtr(e.curSpan); cur != nil && nItems >= cur.FirstItem {
		cur.ItemCount = nItems - cur.FirstItem
	}
	if top.spanIdx >= 0 {
		if sp := e.spanPtr(uint32(top.spanIdx)); sp != nil {
			if top.hasBounds && top.bounds.W > 0 && top.bounds.H > 0 {
				sp.Bounds = unionRectF(sp.Bounds, top.bounds)
			}
			if sp.LayerOpIdx >= 0 && int(sp.LayerOpIdx) < len(seg.LayerOps) {
				if sp.Bounds.W > 0 && sp.Bounds.H > 0 {
					seg.LayerOps[sp.LayerOpIdx].Bounds = unionRectF(seg.LayerOps[sp.LayerOpIdx].Bounds, sp.Bounds)
				}
				if top.hasLocalBounds && top.localBounds.W > 0 && top.localBounds.H > 0 {
					for gi := len(seg.LayerGeos) - 1; gi >= 0; gi-- {
						lg := &seg.LayerGeos[gi]
						if int32(lg.OpIdx) == sp.LayerOpIdx {
							lg.Local = unionRectF(lg.Local, top.localBounds)
							break
						}
					}
				}
			}
			if top.opKind == scene.LayerOpExport {
				if sp.Bounds.W > 0 && sp.Bounds.H > 0 {
					top.exportOp.Bounds = unionRectF(top.exportOp.Bounds, sp.Bounds)
				}
				nextSpanID := uint32(seg.SpanStart) + uint32(len(seg.Spans))
				if top.exportOp.ExportOnly {
					top.exportOp.SpanIdx = uint32(top.spanIdx)
					top.exportOp.SpanCount = max(nextSpanID-uint32(top.spanIdx), 1)
				} else {
					top.exportOp.SpanIdx = nextSpanID
				}
				opIdx := uint32(len(seg.LayerOps))
				sp.LayerOpIdx = int32(opIdx)
				seg.LayerOps = append(seg.LayerOps, top.exportOp)
				if top.localBaseXF != 0 && top.hasLocalBounds && top.localBounds.W > 0 && top.localBounds.H > 0 {
					e.AddLayerGeo(opIdx, top.localBaseXF, top.localBounds)
				}
			}
		}
	}
	if len(e.spanStack) > 0 {
		parent := &e.spanStack[len(e.spanStack)-1]
		if top.hasBounds && top.bounds.W > 0 && top.bounds.H > 0 {
			if !parent.hasBounds {
				parent.bounds = top.bounds
				parent.hasBounds = true
			} else {
				parent.bounds = unionRectF(parent.bounds, top.bounds)
			}
			if parent.spanIdx >= 0 {
				if psp := e.spanPtr(uint32(parent.spanIdx)); psp != nil {
					psp.Bounds = unionRectF(psp.Bounds, parent.bounds)
				}
			}
		}
		if top.hasLocalBounds && top.localBounds.W > 0 && top.localBounds.H > 0 && parent.localBaseXF == top.localBaseXF {
			if !parent.hasLocalBounds {
				parent.localBounds = top.localBounds
				parent.hasLocalBounds = true
			} else {
				parent.localBounds = unionRectF(parent.localBounds, top.localBounds)
			}
			if !top.localBoundsExact {
				parent.localBoundsExact = false
			}
		} else if top.hasBounds && top.bounds.W > 0 && top.bounds.H > 0 {
			mapped := false
			if baseXF, ok := e.TransformAt(parent.localBaseXF); ok {
				var relR geom.RectF
				if top.localBoundsExact && top.hasLocalBounds && top.localBounds.W > 0 && top.localBounds.H > 0 {
					if topXF, okT := e.TransformAt(top.localBaseXF); okT {
						relR, mapped = mapLocalRectBetweenXFs(topXF, baseXF, top.localBounds)
					}
				}
				if !mapped {
					relR, mapped = unprojectWorldRect(baseXF, top.bounds)
				}
				if mapped {
					if !parent.hasLocalBounds {
						parent.localBounds = relR
						parent.hasLocalBounds = true
					} else {
						parent.localBounds = unionRectF(parent.localBounds, relR)
					}
				}
			}
			if !mapped {
				parent.localBoundsExact = false
			}
		}
	}
	nextSpan := uint32(seg.SpanStart) + uint32(len(seg.Spans))
	if top.opKind == scene.LayerOpPush || top.opKind == scene.LayerOpEffect {
		seg.LayerOps = append(seg.LayerOps, scene.LayerOp{Kind: scene.LayerOpPop, SpanIdx: nextSpan})
	} else if top.opKind == scene.LayerOpMaskBegin {
		seg.LayerOps = append(seg.LayerOps, scene.LayerOp{Kind: scene.LayerOpMaskEnd, SpanIdx: nextSpan})
	}
	seg.Spans = append(seg.Spans, scene.SpanDesc{FirstItem: nItems, LayerOpIdx: -1, DepthBiasPassA: true})
	e.curSpan = nextSpan
}

func (e *Encoder) resolveClipForLocalBounds(localBounds [4]float32) (clipIdx int32, culled bool) {
	if e.dynamicClipDepth > 0 {
		return e.curClip, false
	}
	curClip, mi := e.curClip, len(e.clipMeta)-1
	for curClip >= 0 && mi >= 0 && e.clipMeta[mi].axisRect && e.clipMeta[mi].xfIdx == e.curTransform && e.clipMeta[mi].dynXFDepth == e.dynamicXFDepth {
		cr := e.clipMeta[mi].rect
		cx0, cy0, cx1, cy1 := cr[0], cr[1], cr[0]+cr[2], cr[1]+cr[3]
		if localBounds[2] <= cx0 || localBounds[0] >= cx1 || localBounds[3] <= cy0 || localBounds[1] >= cy1 {
			return scene.ClipNone, true
		}
		if localBounds[0] >= cx0 && localBounds[1] >= cy0 && localBounds[2] <= cx1 && localBounds[3] <= cy1 {
			curClip = e.clipMeta[mi].parentIdx
			mi = e.clipMeta[mi].parentMeta
			continue
		}
		break
	}
	return curClip, false
}

// EmitItem appends a GPU primitive item and its matching CullBounds in lockstep.
func (e *Encoder) EmitItem(kind scene.ItemKind, paramID scene.ParamID, aux uint8, xfFlags uint32, geom4, color0, param [4]float32, extra0 float32, localBounds [4]float32, psoBucket uint32) ItemHandle {
	if !e.active() {
		return ItemHandle{}
	}
	if xfFlags == 0 {
		xfFlags = scene.PackXFFlags(e.curTransform, 0)
	}
	clipIdx, culled := e.resolveClipForLocalBounds(localBounds)
	if culled {
		return ItemHandle{}
	}
	seg := e.seg
	slot := uint32(len(seg.Items))
	seg.Items = append(seg.Items, scene.Item{Geom: geom4, Color0: color0, Param: param, Kind: scene.PackItemKind(kind, paramID, aux), ClipIdx: clipIdx, Extra0: extra0, XFFlags: xfFlags})
	seg.Bounds = append(seg.Bounds, scene.CullBounds{LX0: localBounds[0], LY0: localBounds[1], LX1: localBounds[2], LY1: localBounds[3], XFFlags: xfFlags, SpanID: e.curSpan, PSOBucket: psoBucket})
	if kind == scene.KindImage {
		seg.HasImages = true
	} else if kind == scene.KindCustom {
		seg.HasCustom = true
	}
	e.expandActiveSpanBounds(localBounds)
	if sp := e.spanPtr(e.curSpan); sp != nil && uint32(len(seg.Items)) >= sp.FirstItem {
		sp.ItemCount = uint32(len(seg.Items)) - sp.FirstItem
	}
	return ItemHandle{Slot: slot, Gen: uint32(e.snapGen)}
}

func PackRadii4(r [4]float32) (float32, scene.ItemFlags) {
	if r == [4]float32{} {
		return 0, 0
	}
	if r[0] == r[1] && r[1] == r[2] && r[2] == r[3] {
		return max(r[0], 0), 0
	}
	cl := func(v float32) uint32 {
		if v <= 0 {
			return 0
		}
		if v >= 255 {
			return 255
		}
		return uint32(v + 0.5)
	}
	packed := cl(r[0]) | (cl(r[1]) << 8) | (cl(r[2]) << 16) | (cl(r[3]) << 24)
	return math.Float32frombits(packed), scene.FlagRadii4Packed
}

// FillRect emits an analytic rounded-rect item using the active transform and clip.
func (e *Encoder) FillRect(r geom.RectF, radii [4]float32, color [4]float32, paramID scene.ParamID, kind scene.ItemKind, psoBucket uint32) ItemHandle {
	return e.FillRectBorder(r, radii, color, 0, [4]float32{}, paramID, kind, psoBucket)
}

// FillRectBorder emits an analytic rounded-rect with optional fused stroke border using the active transform and clip.
func (e *Encoder) FillRectBorder(r geom.RectF, radii [4]float32, color [4]float32, borderW float32, borderCol [4]float32, paramID scene.ParamID, kind scene.ItemKind, psoBucket uint32) ItemHandle {
	if borderW > 0 && borderCol[3] <= 0 {
		borderW = 0
	}
	return e.FillRectBorderFlags(r, radii, color, borderW, borderCol, paramID, kind, 0, psoBucket)
}

// FillRectBorderFlags emits an analytic rounded-rect with optional fused stroke border and extra item flags (e.g., FlagSquircle, FlagBevel, FlagBorderDashed).
// Unlike FillRectBorder, explicit borderW > 0 is preserved even when borderCol[3] == 0 so hover/reactive bindings can animate alpha from 0.
func (e *Encoder) FillRectBorderFlags(r geom.RectF, radii [4]float32, color [4]float32, borderW float32, borderCol [4]float32, paramID scene.ParamID, kind scene.ItemKind, extraFlags scene.ItemFlags, psoBucket uint32) ItemHandle {
	extra0, flags := PackRadii4(radii)
	flags |= extraFlags
	if e.dynamicClipDepth == 0 && borderW == 0 && extra0 == 0 && extraFlags == 0 && kind == scene.KindRect && paramID == 0 && e.active() {
		if n := len(e.clipMeta); n > 0 && e.curClip >= 0 && e.clipMeta[n-1].axisRect && e.clipMeta[n-1].xfIdx == e.curTransform && e.clipMeta[n-1].dynXFDepth == e.dynamicXFDepth {
			cr := e.clipMeta[n-1].rect
			x0, y0 := max(r.X, float64(cr[0])), max(r.Y, float64(cr[1]))
			x1, y1 := min(r.X+r.W, float64(cr[0]+cr[2])), min(r.Y+r.H, float64(cr[1]+cr[3]))
			if x1 <= x0 || y1 <= y0 {
				return ItemHandle{}
			}
			r = geom.RectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
		}
	}
	bounds := [4]float32{float32(r.X), float32(r.Y), float32(r.X + r.W), float32(r.Y + r.H)}
	geom4 := [4]float32{float32(r.X), float32(r.Y), float32(r.W), float32(r.H)}
	var param [4]float32
	var aux uint8
	if borderW > 0 {
		param = [4]float32{borderW, borderCol[0], borderCol[1], borderCol[2]}
		aux = scene.PackBorderAlpha(borderCol[3])
	} else if kind == scene.KindRect && color[3] >= 0.999 && flags&(scene.FlagParamColor|scene.FlagSquircle|scene.FlagBevel) == 0 {
		flags |= scene.FlagOpaqueRect
	}
	return e.EmitItem(kind, paramID, aux, scene.PackXFFlags(e.curTransform, flags), geom4, color, param, extra0, bounds, psoBucket)
}

// EmitGlyphRun delegates line-broken chunking to scene.AppendGlyphRunChunks
// and returns the ItemHandle of the first emitted run chunk plus total chunks emitted.
func (e *Encoder) EmitGlyphRun(glyphs []scene.GlyphPosInput, originX, originY float32, color [4]float32, paramID scene.ParamID, psoBucket uint32) (ItemHandle, uint32) {
	if !e.active() || len(glyphs) == 0 {
		return ItemHandle{}, 0
	}
	seg := e.seg
	first := uint32(len(seg.Items))
	chunks := scene.AppendGlyphRunChunks(&seg.Items, &seg.Bounds, &seg.Glyphs, seg.GlyphMetrics, glyphs, originX, originY, color, paramID, e.curTransform, e.curClip, e.curSpan, psoBucket)
	if chunks == 0 {
		return ItemHandle{}, 0
	}
	hasClip := len(e.clipMeta) > 0 && e.curClip >= 0
	hasSpan := len(e.spanStack) > 0
	if hasClip || hasSpan {
		for i := first; i < first+chunks; i++ {
			bd := &seg.Bounds[i]
			lb := [4]float32{bd.LX0, bd.LY0, bd.LX1, bd.LY1}
			if hasClip {
				clipIdx, culled := e.resolveClipForLocalBounds(lb)
				if culled {
					bd.LX1 = bd.LX0
					bd.GlyphCount = 0
					seg.Items[i].Param[1] = 0
					seg.Items[i].Geom[3] = 0
					seg.Items[i].ClipIdx = e.curClip
					continue
				}
				seg.Items[i].ClipIdx = clipIdx
			}
			if hasSpan && bd.LX1 > bd.LX0 && bd.LY1 > bd.LY0 {
				e.expandActiveSpanBounds(lb)
			}
		}
	}
	if sp := e.spanPtr(e.curSpan); sp != nil && uint32(len(seg.Items)) >= sp.FirstItem {
		sp.ItemCount = uint32(len(seg.Items)) - sp.FirstItem
	}
	return ItemHandle{Slot: first, Gen: uint32(e.snapGen)}, chunks
}

// AddHit appends a spatial or scrollable hit region bound to the active transform and clip.
func (e *Encoder) AddHit(reg hit.Region) {
	if !e.active() || reg.NodeID == 0 {
		return
	}
	reg.XFIdx = e.curTransform
	reg.ClipIdx = e.curClip
	if reg.ScrollChX != 0 || reg.ScrollChY != 0 {
		reg.Flags |= hit.FlagScrollable
	}
	e.seg.Hits = append(e.seg.Hits, reg)
}

// AddDropTarget registers a drop target descriptor for lock-free L1 hit-testing.
func (e *Encoder) AddDropTarget(nodeID uint64, nodeGen uint32, formats []transfer.Format) {
	if !e.active() || nodeID == 0 {
		return
	}
	e.seg.DropTargets = append(e.seg.DropTargets, DropTargetDesc{NodeID: nodeID, Gen: nodeGen, AcceptFormats: formats})
}

// BindChannel appends a pointer-free L2->L1 ChannelBind edge.
func (e *Encoder) BindChannel(bind ChannelBind) {
	if !e.active() {
		return
	}
	e.seg.ChannelBinds = append(e.seg.ChannelBinds, bind)
}

// AddAnimNode appends a pointer-free L1 implicit animation descriptor for the current segment.
// Static nodes (Key == 0 or Flags == 0) are ignored at zero cost.
func (e *Encoder) AddAnimNode(node AnimNode) {
	if !e.active() || node.Key == 0 || node.Flags == 0 {
		return
	}
	e.seg.AnimNodes = append(e.seg.AnimNodes, node)
}

// InteractiveTransformOpts configures optional hover suppression and exit spring
// parameters for BindInteractiveTransform.
type InteractiveTransformOpts struct {
	SuppressHover bool
	HasOutSpring  bool
	OutSpring     motion.SpringSpec
}

// BindInteractiveTransform declares a zero-idle-cost interactive Scale/Translate lease
// (EventHover, EventPress, or EventFocusVisible) targeting xfSlot around optional origin (ox, oy).
func (e *Encoder) BindInteractiveTransform(
	xfSlot uint16, nodeID uint64, nodeGen uint32, mask EventMask,
	tx, ty, sx, sy float32, hasScale, hasOrigin bool, ox, oy float32,
	bounds geom.RectF, spring motion.SpringSpec,
	opts ...InteractiveTransformOpts,
) {
	if !e.active() || nodeID == 0 || xfSlot == 0 || mask == EventDirect {
		return
	}
	if hasScale && sy == 0 && sx != 0 {
		sy = sx
	}
	packSpring := func(sp motion.SpringSpec) (stiff, damp, mass, sEps, vEps float32) {
		if sp.Instant || sp.Stiffness <= 0 {
			return 0, 0, 0, 0, 0
		}
		stiff = float32(sp.Stiffness)
		damp = float32(sp.Damping)
		if damp <= 0 {
			damp = 34
		}
		mass = float32(sp.Mass)
		if mass <= 0 {
			mass = 1
		}
		return stiff, damp, mass, float32(sp.SettleEps), float32(sp.VelocityEps)
	}
	stiff, damp, mass, sEps, vEps := packSpring(spring)
	cb := ChannelBind{
		TargetKind:        TargetTransform2D,
		EventMask:         mask,
		HasScale:          hasScale,
		IndependentScale:  hasScale && sx != sy,
		HasOrigin:         hasOrigin,
		TargetSlot:        uint32(xfSlot),
		NodeID:            nodeID,
		NodeGen:           nodeGen,
		FromScalar:        [4]float32{0, 0, 1, 1},
		ToScalar:          [4]float32{tx, ty, sx, sy},
		OriginX:           ox,
		OriginY:           oy,
		SpringStiffness:   stiff,
		SpringDamping:     damp,
		SpringMass:        mass,
		SpringSettleEps:   sEps,
		SpringVelocityEps: vEps,
		Bounds:            bounds,
	}
	if len(opts) > 0 {
		o := opts[0]
		cb.SuppressHover = mask == EventHover && o.SuppressHover
		if o.HasOutSpring {
			cb.HasOutSpring = true
			cb.OutSpringStiffness, cb.OutSpringDamping, cb.OutSpringMass, cb.OutSpringSettleEps, cb.OutSpringVelEps = packSpring(o.OutSpring)
			cb.OutSpringInstant = o.OutSpring.Instant || cb.OutSpringStiffness <= 0
		}
	}
	e.BindChannel(cb)
}

// AddAnchor records a layout-resolved anchor descriptor for OS flyout/overlay placement.
func (e *Encoder) AddAnchor(nodeID uint64, localRect geom.RectF, zOrder int32, visible bool) {
	if !e.active() || nodeID == 0 {
		return
	}
	e.seg.Anchors = append(e.seg.Anchors, scene.AnchorDesc{NodeID: nodeID, XFIdx: e.curTransform, ClipIdx: e.curClip, LocalRect: localRect, ZOrder: zOrder, Visible: visible})
}

// AddLayerGeo records layout-local bounds and active transform slot for a pushed LayerOp.
func (e *Encoder) AddLayerGeo(opIdx uint32, xfIdx uint16, local geom.RectF) {
	if !e.active() || xfIdx == 0 || local.W <= 0 || local.H <= 0 {
		return
	}
	e.seg.LayerGeos = append(e.seg.LayerGeos, LayerGeo{OpIdx: opIdx, XFIdx: xfIdx, ClipIdx: scene.ClipNone, Local: local})
}

// AddClippedLayerGeo records layout-local bounds, active transform slot, and
// active clip chain for a pushed LayerOp (such as Canvas.PunchHole) so L1
// scroll and transform ticks reproject and clip the layer bounds cleanly.
func (e *Encoder) AddClippedLayerGeo(opIdx uint32, xfIdx uint16, clipIdx int32, local geom.RectF) {
	if !e.active() || local.W <= 0 || local.H <= 0 {
		return
	}
	if xfIdx == 0 && clipIdx < 0 {
		return
	}
	e.seg.LayerGeos = append(e.seg.LayerGeos, LayerGeo{OpIdx: opIdx, XFIdx: xfIdx, ClipIdx: clipIdx, Local: local})
}

// ProjectClipChain projects and intersects clipIdx and its ancestor clip chain
// into surface DIPs using the encoder's active transform and clip tables.
func (e *Encoder) ProjectClipChain(clipIdx int32) (geom.RectF, bool) {
	if !e.active() || clipIdx < 0 {
		return geom.RectF{}, false
	}
	var out geom.RectF
	has := false
	for ci, steps := clipIdx, 0; ci >= 0 && steps < 64; steps++ {
		cn, ok := e.ClipAt(ci)
		if !ok {
			break
		}
		pr := geom.RectF{X: float64(cn.Rect[0]), Y: float64(cn.Rect[1]), W: float64(cn.Rect[2]), H: float64(cn.Rect[3])}
		if cn.XFIdx != 0 {
			if xf, okXF := e.TransformAt(uint16(cn.XFIdx)); okXF {
				if proj, okP := scene.ProjectRectH(xf, pr); okP {
					pr = proj
				}
			}
		}
		if !has {
			out, has = pr, true
		} else {
			x0, y0 := max(out.X, pr.X), max(out.Y, pr.Y)
			x1, y1 := min(out.X+out.W, pr.X+pr.W), min(out.Y+out.H, pr.Y+pr.H)
			out = geom.RectF{X: x0, Y: y0, W: max(x1-x0, 0), H: max(y1-y0, 0)}
		}
		if cn.ParentIdx == ci {
			break
		}
		ci = cn.ParentIdx
	}
	return out, has
}

// AddNativeView records an under-surface embedded native view in the active segment.
func (e *Encoder) AddNativeView(desc NativeViewDesc) {
	if !e.active() || desc.View == nil {
		return
	}
	desc.XFIdx = e.curTransform
	desc.ClipIdx = e.curClip
	desc.HitEndIdx = len(e.seg.Hits)
	desc.LayerOpCount = 0
	for _, fr := range e.spanStack {
		if fr.opKind != scene.LayerOpPush || fr.spanIdx < 0 {
			continue
		}
		sp := e.spanPtr(uint32(fr.spanIdx))
		if sp == nil || sp.LayerOpIdx < 0 || int(sp.LayerOpIdx) >= len(e.seg.LayerOps) {
			continue
		}
		if int(desc.LayerOpCount) < len(desc.LayerOpIdx) {
			desc.LayerOpIdx[desc.LayerOpCount] = sp.LayerOpIdx
			desc.LayerOpCount++
		} else {
			desc.StaticOpacity *= e.seg.LayerOps[sp.LayerOpIdx].Opacity
		}
	}
	e.seg.NativeViews = append(e.seg.NativeViews, desc)
}

// SegmentNativeViewCount returns the number of NativeViews encoded in the active segment.
func (e *Encoder) SegmentNativeViewCount() int {
	if !e.active() {
		return 0
	}
	return len(e.seg.NativeViews)
}

func (e *Encoder) AddAccessNode(n input.AccessNode) {
	e.AddAccessNodeAt(n, n.Bounds)
}

func (e *Encoder) AddAccessNodeAt(n input.AccessNode, local geom.RectF) {
	if !e.active() {
		return
	}
	e.seg.AccessNodes = append(e.seg.AccessNodes, n)
	e.seg.AccessGeos = append(e.seg.AccessGeos, AccessGeo{NodeID: n.ID, XFIdx: e.curTransform, Local: local})
}

func (e *Encoder) AddViewport(vp ViewportWindow) {
	if !e.active() {
		return
	}
	e.seg.Viewports = append(e.seg.Viewports, vp)
}

// AddCompositorLayer appends a promoted OS compositor layer bound to the active transform when XFIdx == 0,
// returning its index within the transaction's CompositorLayers slice.
func (e *Encoder) AddCompositorLayer(layer scene.CompositorLayer) uint32 {
	if !e.active() {
		return 0
	}
	if layer.XFIdx == 0 {
		layer.XFIdx = e.curTransform
	}
	e.txn.HasOSLayers = true
	idx := uint32(len(e.txn.CompositorLayers))
	e.txn.CompositorLayers = append(e.txn.CompositorLayers, layer)
	e.txn.CompositorClips = append(e.txn.CompositorClips, e.curClip)
	return idx
}

// AddOverlayLayer appends a floating OS overlay candidate bound to the active transform.
func (e *Encoder) AddOverlayLayer(layer scene.OverlayLayer) {
	if !e.active() {
		return
	}
	localRect, localClip := layer.Rect, layer.Clip
	if e.curTransform != 0 {
		if xf, ok := e.TransformAt(e.curTransform); ok {
			if pr, okP := scene.ProjectRectH(xf, localRect); okP {
				layer.Rect = pr
			}
			if localClip.W > 0 && localClip.H > 0 {
				if pr, okP := scene.ProjectRectH(xf, localClip); okP {
					layer.Clip = pr
				}
			}
		}
	}
	e.txn.HasOSLayers = true
	idx := uint32(len(e.txn.OverlayLayers))
	e.txn.OverlayLayers = append(e.txn.OverlayLayers, layer)
	if e.curTransform != 0 {
		e.txn.OverlayGeos = append(e.txn.OverlayGeos, OverlayGeo{LayerIdx: idx, XFIdx: e.curTransform, LocalRect: localRect, LocalClip: localClip})
	}
}

// AddDriverOverlay appends a driver-animated overlay layer bound to the active transform when XFIdx == 0.
func (e *Encoder) AddDriverOverlay(layer scene.DriverOverlayLayer) {
	if !e.active() {
		return
	}
	if layer.XFIdx == 0 {
		layer.XFIdx = e.curTransform
	}
	e.txn.HasOSLayers = true
	e.txn.DriverOverlays = append(e.txn.DriverOverlays, layer)
}

func (e *Encoder) expandActiveSpanBounds(localBounds [4]float32) {
	n := len(e.spanStack)
	if n == 0 {
		return
	}
	xf, okXF := e.TransformAt(e.curTransform)
	if !okXF {
		return
	}
	lb := geom.RectF{X: float64(localBounds[0]), Y: float64(localBounds[1]), W: float64(localBounds[2] - localBounds[0]), H: float64(localBounds[3] - localBounds[1])}
	r, ok := scene.ProjectRectH(xf, lb)
	if !ok {
		return
	}
	frame := &e.spanStack[n-1]
	if !frame.hasBounds {
		frame.bounds = r
		frame.hasBounds = true
	} else {
		frame.bounds = unionRectF(frame.bounds, r)
	}
	if e.curTransform == frame.localBaseXF {
		if !frame.hasLocalBounds {
			frame.localBounds = lb
			frame.hasLocalBounds = true
		} else {
			frame.localBounds = unionRectF(frame.localBounds, lb)
		}
	} else {
		mapped := false
		if baseXF, okB := e.TransformAt(frame.localBaseXF); okB {
			relR, okM := mapLocalRectBetweenXFs(xf, baseXF, lb)
			if !okM {
				relR, okM = unprojectWorldRect(baseXF, r)
			}
			if okM {
				mapped = true
				if !frame.hasLocalBounds {
					frame.localBounds = relR
					frame.hasLocalBounds = true
				} else {
					frame.localBounds = unionRectF(frame.localBounds, relR)
				}
			}
		}
		if !mapped {
			frame.localBoundsExact = false
		}
	}
	if frame.spanIdx >= 0 {
		if sp := e.spanPtr(uint32(frame.spanIdx)); sp != nil {
			sp.Bounds = unionRectF(sp.Bounds, frame.bounds)
		}
	}
}

func isFiniteF32(v float32) bool {
	f := float64(v)
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

func unprojectWorldRect(baseXF scene.TransformGPU, r geom.RectF) (geom.RectF, bool) {
	if r.W <= 0 || r.H <= 0 {
		return geom.RectF{}, false
	}
	x0, y0 := float32(r.X), float32(r.Y)
	x1, y1 := float32(r.X+r.W), float32(r.Y+r.H)
	if baseXF.IsAxisAligned != 0 && baseXF.IsPersp == 0 {
		lx0, ly0, ok0 := scene.UnprojectPoint(baseXF, x0, y0)
		if !ok0 || !isFiniteF32(lx0) || !isFiniteF32(ly0) {
			return geom.RectF{}, false
		}
		lx1, ly1, ok1 := scene.UnprojectPoint(baseXF, x1, y1)
		if !ok1 || !isFiniteF32(lx1) || !isFiniteF32(ly1) {
			return geom.RectF{}, false
		}
		minX, maxX := min(lx0, lx1), max(lx0, lx1)
		minY, maxY := min(ly0, ly1), max(ly0, ly1)
		return geom.RectF{X: float64(minX), Y: float64(minY), W: float64(maxX - minX), H: float64(maxY - minY)}, maxX > minX && maxY > minY
	}
	corners := [4][2]float32{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
	var minX, minY, maxX, maxY float32
	for i, c := range corners {
		lx, ly, ok := scene.UnprojectPoint(baseXF, c[0], c[1])
		if !ok || !isFiniteF32(lx) || !isFiniteF32(ly) {
			return geom.RectF{}, false
		}
		if i == 0 {
			minX, maxX, minY, maxY = lx, lx, ly, ly
		} else {
			if lx < minX {
				minX = lx
			}
			if lx > maxX {
				maxX = lx
			}
			if ly < minY {
				minY = ly
			}
			if ly > maxY {
				maxY = ly
			}
		}
	}
	return geom.RectF{X: float64(minX), Y: float64(minY), W: float64(maxX - minX), H: float64(maxY - minY)}, maxX > minX && maxY > minY
}

func mapLocalRectBetweenXFs(srcXF, dstXF scene.TransformGPU, lb geom.RectF) (geom.RectF, bool) {
	if lb.W <= 0 || lb.H <= 0 {
		return geom.RectF{}, false
	}
	x0, y0 := float32(lb.X), float32(lb.Y)
	x1, y1 := float32(lb.X+lb.W), float32(lb.Y+lb.H)
	if srcXF.IsAxisAligned != 0 && srcXF.IsPersp == 0 && dstXF.IsAxisAligned != 0 && dstXF.IsPersp == 0 {
		wx0, wy0, _, ok0 := scene.ProjectPointH(srcXF, x0, y0)
		wx1, wy1, _, ok1 := scene.ProjectPointH(srcXF, x1, y1)
		if !ok0 || !ok1 {
			return geom.RectF{}, false
		}
		lx0, ly0, okU0 := scene.UnprojectPoint(dstXF, wx0, wy0)
		lx1, ly1, okU1 := scene.UnprojectPoint(dstXF, wx1, wy1)
		if !okU0 || !okU1 || !isFiniteF32(lx0) || !isFiniteF32(ly0) || !isFiniteF32(lx1) || !isFiniteF32(ly1) {
			return geom.RectF{}, false
		}
		minX, maxX := min(lx0, lx1), max(lx0, lx1)
		minY, maxY := min(ly0, ly1), max(ly0, ly1)
		return geom.RectF{X: float64(minX), Y: float64(minY), W: float64(maxX - minX), H: float64(maxY - minY)}, maxX > minX && maxY > minY
	}
	corners := [4][2]float32{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
	var minX, minY, maxX, maxY float32
	for i, c := range corners {
		wx, wy, _, okP := scene.ProjectPointH(srcXF, c[0], c[1])
		if !okP || !isFiniteF32(wx) || !isFiniteF32(wy) {
			return geom.RectF{}, false
		}
		lx, ly, okU := scene.UnprojectPoint(dstXF, wx, wy)
		if !okU || !isFiniteF32(lx) || !isFiniteF32(ly) {
			return geom.RectF{}, false
		}
		if i == 0 {
			minX, maxX, minY, maxY = lx, lx, ly, ly
		} else {
			if lx < minX {
				minX = lx
			}
			if lx > maxX {
				maxX = lx
			}
			if ly < minY {
				minY = ly
			}
			if ly > maxY {
				maxY = ly
			}
		}
	}
	return geom.RectF{X: float64(minX), Y: float64(minY), W: float64(maxX - minX), H: float64(maxY - minY)}, maxX > minX && maxY > minY
}

func unionRectF(a, b geom.RectF) geom.RectF {
	if a.W <= 0 || a.H <= 0 {
		return b
	}
	if b.W <= 0 || b.H <= 0 {
		return a
	}
	x0 := min(a.X, b.X)
	y0 := min(a.Y, b.Y)
	x1 := max(a.X+a.W, b.X+b.W)
	y1 := max(a.Y+a.H, b.Y+b.H)
	return geom.RectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}
