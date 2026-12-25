package rt

import (
	"math"
	"slices"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/hit"
)

// SegmentID identifies a persistent segment owned by L1's SceneStore.
type SegmentID uint64

// OrderEntry references an ordered segment in a SceneTxn with inherited
// parent transform and clip slots.
type OrderEntry struct {
	ID       SegmentID
	BaseXF   uint16
	BaseClip int32
}

// segPayload holds segment-local scene primitives and metadata encoded directly
// into SceneStore-owned backing buffers without intermediate FrameSnapshot staging.
//
// All per-segment pools are 0-based (or 1-based for sentinel-headed Params and
// CustomBindings) so rebasing into materialized GPUScene pools is uniform addition.
type segPayload struct {
	OriginX, OriginY float32
	BaseXF           uint16
	BaseClip         int32
	XFStart          uint16
	ClipStart        int32
	ParamStart       uint32
	GlyphStart       uint32
	BrushStart       uint32
	StopStart        uint32
	ItemStart        uint32
	CustomBindStart  uint16
	SpanStart        int32
	LayerOpStart     int32
	HasImages        bool
	HasCustom        bool
	DevOn            bool
	HasLayerOp       bool

	Items          []scene.Item
	Bounds         []scene.CullBounds
	Transforms     []scene.TransformGPU
	TransformNodes []TransformNode
	Clips          []scene.ClipNode
	Params         []scene.ParamEntry
	Glyphs         []scene.GlyphInst
	GlyphMetrics   []scene.GlyphMetric
	Brushes        []scene.BrushGPU
	GradStops      []scene.GradientStopGPU
	CustomBindings []scene.CustomTexBinding
	Spans          []scene.SpanDesc
	LayerOps       []scene.LayerOp
	Hits           []hit.Region
	DropTargets    []DropTargetDesc
	ChannelBinds   []ChannelBind
	AnimNodes      []AnimNode
	AccessNodes    []input.AccessNode
	AccessGeos     []AccessGeo
	LayerGeos      []LayerGeo
	NativeViews    []NativeViewDesc
	Anchors        []scene.AnchorDesc
	Viewports      []ViewportWindow
	DevItemToNode  []uint64
}

func (p *segPayload) reset() {
	clear(p.NativeViews)
	*p = segPayload{
		BaseClip:       scene.ClipNone,
		Items:          p.Items[:0],
		Bounds:         p.Bounds[:0],
		Transforms:     p.Transforms[:0],
		TransformNodes: p.TransformNodes[:0],
		Clips:          p.Clips[:0],
		Params:         p.Params[:0],
		Glyphs:         p.Glyphs[:0],
		GlyphMetrics:   p.GlyphMetrics[:0],
		Brushes:        p.Brushes[:0],
		GradStops:      p.GradStops[:0],
		CustomBindings: p.CustomBindings[:0],
		Spans:          p.Spans[:0],
		LayerOps:       p.LayerOps[:0],
		Hits:           p.Hits[:0],
		DropTargets:    p.DropTargets[:0],
		ChannelBinds:   p.ChannelBinds[:0],
		AnimNodes:      p.AnimNodes[:0],
		AccessNodes:    p.AccessNodes[:0],
		AccessGeos:     p.AccessGeos[:0],
		LayerGeos:      p.LayerGeos[:0],
		NativeViews:    p.NativeViews[:0],
		Anchors:        p.Anchors[:0],
		Viewports:      p.Viewports[:0],
		DevItemToNode:  p.DevItemToNode[:0],
	}
}

func (p *segPayload) hasContent() bool {
	return len(p.Items) > 0 ||
		len(p.Transforms) > 0 ||
		len(p.Clips) > 0 ||
		len(p.LayerOps) > 0 ||
		len(p.Spans) > 0 ||
		len(p.Anchors) > 0 ||
		len(p.Hits) > 0 ||
		len(p.ChannelBinds) > 0 ||
		len(p.AnimNodes) > 0 ||
		len(p.AccessNodes) > 0 ||
		len(p.NativeViews) > 0 ||
		len(p.Viewports) > 0
}

type stagedSeg struct {
	id          SegmentID
	payload     *segPayload
	dynamic     bool
	localDamage []geom.RectF
}

func (s *stagedSeg) reset() {
	s.id = 0
	s.payload = nil
	s.dynamic = false
	s.localDamage = s.localDamage[:0]
}

// SceneTxn is a synchronous, reusable direct-to-store commit transaction owned by
// SceneStore / Surface. L2 encodes frame-global tables (Transforms, Clips, OS layers)
// into SceneTxn and encodes each dirty segment directly into a store-owned segPayload.
type SceneTxn struct {
	store *SceneStore

	Gen               uint64
	LayoutWidth       float32
	LayoutHeight      float32
	Scale             float32
	ClearColor        [4]float32
	Opaque            bool
	HasClearState     bool
	HasExplicitDamage bool
	FullDamage        bool
	FullReplace       bool
	HasSharedXFs      bool
	HasCurveTable     bool
	CurveAppendOnly   bool
	HasOSLayers       bool
	CurveTableEpoch   uint64
	CurveCompactEpoch uint64
	HasAccessFocus    bool
	AccessFocus       uint64
	HasFocusState     bool
	FocusedNode       uint64
	FocusedGen        uint32
	FocusVisible      bool
	Resources         gpu.Resources

	DamageRects    []geom.RectF
	Deletes        []SegmentID
	Order          []OrderEntry
	Transforms     []scene.TransformGPU
	TransformNodes []TransformNode
	Clips          []scene.ClipNode
	SceneFlags     uint8

	// Shared curves synced from L2 vector SVG table when HasCurveTable is true.
	CurveShapes  []scene.CurveShapeGPU
	CurveBands   []scene.CurveBandGPU
	CurveIndices []uint32
	CurveSegs    []scene.CurveSegGPU

	// Frame-level OS promotion layers when HasOSLayers is true.
	CompositorLayers []scene.CompositorLayer
	CompositorClips  []int32
	OverlayLayers    []scene.OverlayLayer
	OverlayGeos      []OverlayGeo
	DriverOverlays   []scene.DriverOverlayLayer

	staged []stagedSeg
}

// Reset clears SceneTxn slices while preserving per-slot segPayload backing capacities
// across frames so segment slot i always reuses warmed capacities for that emit position.
func (t *SceneTxn) Reset() {
	if t == nil {
		return
	}
	for i := range t.staged {
		t.staged[i].id, t.staged[i].dynamic, t.staged[i].localDamage = 0, false, t.staged[i].localDamage[:0]
		if t.staged[i].payload != nil {
			t.staged[i].payload.reset()
		}
	}
	*t = SceneTxn{
		store:            t.store,
		staged:           t.staged[:0],
		DamageRects:      t.DamageRects[:0],
		Deletes:          t.Deletes[:0],
		Order:            t.Order[:0],
		Transforms:       t.Transforms[:0],
		TransformNodes:   t.TransformNodes[:0],
		Clips:            t.Clips[:0],
		CurveShapes:      t.CurveShapes[:0],
		CurveBands:       t.CurveBands[:0],
		CurveIndices:     t.CurveIndices[:0],
		CurveSegs:        t.CurveSegs[:0],
		CompositorLayers: t.CompositorLayers[:0],
		CompositorClips:  t.CompositorClips[:0],
		OverlayLayers:    t.OverlayLayers[:0],
		OverlayGeos:      t.OverlayGeos[:0],
		DriverOverlays:   t.DriverOverlays[:0],
	}
}

// StagedCount returns the number of segments encoded into this transaction so far.
func (t *SceneTxn) StagedCount() int {
	if t == nil {
		return 0
	}
	return len(t.staged)
}

// acquireOpenPayload returns the warmed segPayload for the next segment slot (index len(t.staged))
// without advancing len(t.staged) until commitOpenPayload seals it.
func (t *SceneTxn) acquireOpenPayload() *segPayload {
	n := len(t.staged)
	if cap(t.staged) > n {
		slot := &t.staged[:n+1][n]
		if slot.payload == nil {
			slot.payload = &segPayload{BaseClip: scene.ClipNone}
		} else {
			slot.payload.reset()
		}
		return slot.payload
	}
	p := &segPayload{BaseClip: scene.ClipNone}
	t.staged = append(t.staged, stagedSeg{payload: p})
	t.staged = t.staged[:n]
	return p
}

func (t *SceneTxn) commitOpenPayload(id SegmentID, p *segPayload, dynamic bool, localDmg []geom.RectF) {
	n := len(t.staged)
	t.staged = t.staged[:n+1]
	ss := &t.staged[n]
	ss.id = id
	ss.payload = p
	ss.dynamic = dynamic
	if len(localDmg) > 0 {
		ss.localDamage = append(ss.localDamage[:0], localDmg...)
	} else {
		ss.localDamage = ss.localDamage[:0]
	}
}

type storeSeg struct {
	id SegmentID
	segPayload

	customBindOff   uint16
	activeSpan      uint32
	inOrder         bool
	touchedInBatch  bool
	canPrefixPatch  bool
	endCursorsValid bool
	endSceneFlags   uint8
	endCurSpan      uint32
	xfEnd           uint32
	clipEnd         uint32
	paramEnd        uint32
	glyphEnd        uint32
	brushEnd        uint32
	stopEnd         uint32
	customBindEnd   uint32
	itemEnd         uint32
	spanEnd         uint32
	layerOpEnd      uint32
	anchorEnd       uint32
	hitEnd          uint32
	dropEnd         uint32
	bindEnd         uint32
	animEnd         uint32
	accessEnd       uint32
	layerGeoEnd     uint32
	nativeViewEnd   uint32
	vpEnd           uint32
	devNodeEnd      uint32

	// Live pool coordinates in materialized SceneMeta / GPUScene.
	itemStart, itemCap               uint32
	layerOpOff                       uint32
	glyphStartPool                   uint32
	glyphCap                         uint32
	paramStartPool                   uint32
	paramCap                         uint32
	brushStartPool                   uint32
	brushCap                         uint32
	stopStartPool                    uint32
	stopCap                          uint32
	globalBaseXF                     uint16
	globalBaseClip                   int32
	xfOff                            uint16
	clipOff                          int32
	hitStart, hitCount               uint32
	dropStart, dropCount             uint32
	bindStart, bindCount             uint32
	animStart, animCount             uint32
	accessStart, accessCount         uint32
	nativeViewStart, nativeViewCount uint32
	vpStart, vpCount                 uint32
	needsHeadroom                    bool
	itemsChanged                     bool
	glyphsChanged                    bool
	paramsChanged                    bool
	inNewOrder                       bool
	tailMoved                        bool
	sharedMoved                      bool
	wasInOrderBefore                 bool
}

// takePayload transfers p into s in O(1) by swapping payload contents and returning
// s's previous backing slices in p for recycling into SceneStore.freePayloads.
func (s *storeSeg) takePayload(p *segPayload, dynamic bool) {
	s.segPayload, *p = *p, s.segPayload
	if dynamic {
		s.needsHeadroom = true
	}
}

// SceneStore is the L1-owned persistent retained segment store.
// L2 encodes segments directly into store-owned payloads via SceneTxn + Encoder;
// SceneStore patches GPUScene pools in-place when capacities fit (emitting minimal
// Dirty*Ranges for L0 partial UMA sync) and re-materializes ordered pools when
// segments reorder, insert, delete, or overflow.
type SceneStore struct {
	version           uint64
	curveVersion      uint64
	metricVersion     uint64
	brushVersion      uint64
	byID              map[SegmentID]*storeSeg
	order             []SegmentID
	oldOrderScratch   []SegmentID
	freeSegs          []*storeSeg
	metricMap         map[scene.GlyphMetric]uint16
	metricRemap       []uint16
	sharedXFs         []scene.TransformGPU
	sharedXFNodes     []TransformNode
	sharedClips       []scene.ClipNode
	curveShapes       []scene.CurveShapeGPU
	curveBands        []scene.CurveBandGPU
	curveIndices      []uint32
	curveSegs         []scene.CurveSegGPU
	curveTableEpoch   uint64
	curveCompactEpoch uint64
	hasCurveTable     bool
	compositorLayers  []scene.CompositorLayer
	compositorClips   []int32
	overlayLayers     []scene.OverlayLayer
	overlayGeos       []OverlayGeo
	driverOverlays    []scene.DriverOverlayLayer
	layoutW           float32
	layoutH           float32
	scale             float32
	clearColor        [4]float32
	opaque            bool
	accessFocus       uint64
	focusedNode       uint64
	focusedGen        uint32
	focusVisible      bool
	dirtyApplied      bool
	pendingLocalDmg   []localDamageRec
	pendingWorldDmg   []geom.RectF
	xfDirtyScratch    []bool
	clipDirtyScratch  []bool
}

func (st *SceneStore) ensureInit() {
	if st.byID == nil {
		st.byID = make(map[SegmentID]*storeSeg, 64)
		st.metricMap = make(map[scene.GlyphMetric]uint16, 256)
		st.pendingLocalDmg = make([]localDamageRec, 0, 16)
		st.pendingWorldDmg = make([]geom.RectF, 0, 16)
	}
}

func (st *SceneStore) allocSeg(id SegmentID) *storeSeg {
	if n := len(st.freeSegs); n > 0 {
		seg := st.freeSegs[n-1]
		st.freeSegs = st.freeSegs[:n-1]
		seg.segPayload.reset()
		p := seg.segPayload
		*seg = storeSeg{id: id, segPayload: p}
		return seg
	}
	return &storeSeg{id: id, segPayload: segPayload{BaseClip: scene.ClipNone}}
}

func (st *SceneStore) freeSeg(seg *storeSeg) {
	if seg != nil && len(st.freeSegs) < 256 {
		st.freeSegs = append(st.freeSegs, seg)
	}
}

func (st *SceneStore) resetAll() {
	for id, seg := range st.byID {
		delete(st.byID, id)
		st.freeSeg(seg)
	}
	st.order = st.order[:0]
}

// BeginTxn initializes dst for a direct-to-store commit transaction bound to st.
func (st *SceneStore) BeginTxn(dst *SceneTxn) *SceneTxn {
	if dst == nil {
		dst = &SceneTxn{}
	}
	dst.store = st
	dst.Reset()
	return dst
}

// CommitResult summarizes an L1 SceneStore.Apply step.
type CommitResult struct {
	AnyChange           bool
	FullMaterialize     bool
	StructuralBindsDiff bool
	HitsChanged         bool
	DropTargetsChanged  bool
	AccessChanged       bool
}

// Apply merges txn into SceneStore, patching work and meta in-place when possible
// or re-materializing ordered pools when layout order, resources, or segment capacities change.
func (st *SceneStore) Apply(txn *SceneTxn, work *scene.GPUScene, meta *SceneMeta, hitIdx *hit.Index, access *AccessSync, dirty *DirtyGrid) CommitResult {
	return st.ApplyTxn(txn, work, meta, hitIdx, access, dirty, false)
}

// ApplyTxn merges txn into SceneStore; when accumulate is true, previously recorded
// Dirty*Ranges, FullPoolDirty, and pendingLocalDmg from earlier commits in the same frame are preserved.
func (st *SceneStore) ApplyTxn(txn *SceneTxn, work *scene.GPUScene, meta *SceneMeta, hitIdx *hit.Index, access *AccessSync, dirty *DirtyGrid, accumulate bool) CommitResult {
	var res CommitResult
	if txn == nil || work == nil || meta == nil {
		return res
	}
	st.ensureInit()
	txn.store = st
	if !accumulate {
		st.pendingLocalDmg = st.pendingLocalDmg[:0]
		st.pendingWorldDmg = st.pendingWorldDmg[:0]
	}

	orderSame := !txn.FullReplace && len(st.order) > 0 && len(txn.Deletes) == 0 && work.StoreVersion != 0
	if orderSame && len(txn.Order) > 0 {
		if len(txn.Order) != len(st.order) {
			orderSame = false
		} else {
			for i, oe := range txn.Order {
				seg := st.byID[oe.ID]
				if oe.ID != st.order[i] || seg == nil || oe.BaseXF != seg.globalBaseXF || oe.BaseClip != seg.globalBaseClip {
					orderSame = false
					break
				}
			}
		}
	}
	sharedSame := true
	if txn.HasSharedXFs {
		sharedSame = slices.Equal(st.sharedXFs, txn.Transforms) && slices.Equal(st.sharedXFNodes, txn.TransformNodes) && slices.Equal(st.sharedClips, txn.Clips)
	}
	sharedInPlace := !sharedSame && txn.HasSharedXFs && !txn.FullReplace && work.StoreVersion != 0 &&
		len(txn.Transforms) > 0 && len(txn.Transforms) == len(st.sharedXFs) && len(txn.Transforms) <= len(work.Transforms) && len(meta.TransformNodes) == len(work.Transforms) &&
		len(txn.Clips) == len(st.sharedClips) && len(txn.Clips) <= len(work.Clips)
	curveSame := true
	curveAppendOnly := false
	if txn.HasCurveTable {
		if txn.CurveTableEpoch != 0 && st.curveTableEpoch != 0 && txn.CurveTableEpoch == st.curveTableEpoch &&
			(txn.CurveCompactEpoch == 0 || txn.CurveCompactEpoch == st.curveCompactEpoch) {
			curveSame = st.hasCurveTable
		} else if txn.CurveAppendOnly && !txn.FullReplace && st.hasCurveTable &&
			txn.CurveCompactEpoch != 0 && txn.CurveCompactEpoch == st.curveCompactEpoch {
			if len(txn.CurveShapes) == 0 && len(txn.CurveBands) == 0 &&
				len(txn.CurveIndices) == 0 && len(txn.CurveSegs) == 0 {
				curveSame = true
			} else {
				curveSame = false
				curveAppendOnly = true
			}
		} else if st.hasCurveTable &&
			len(txn.CurveShapes) >= len(st.curveShapes) &&
			len(txn.CurveBands) >= len(st.curveBands) &&
			len(txn.CurveIndices) >= len(st.curveIndices) &&
			len(txn.CurveSegs) >= len(st.curveSegs) &&
			((txn.CurveCompactEpoch != 0 && txn.CurveCompactEpoch == st.curveCompactEpoch) ||
				(slices.Equal(st.curveShapes, txn.CurveShapes[:len(st.curveShapes)]) &&
					slices.Equal(st.curveBands, txn.CurveBands[:len(st.curveBands)]) &&
					slices.Equal(st.curveIndices, txn.CurveIndices[:len(st.curveIndices)]) &&
					slices.Equal(st.curveSegs, txn.CurveSegs[:len(st.curveSegs)]))) {
			if len(txn.CurveShapes) == len(st.curveShapes) &&
				len(txn.CurveBands) == len(st.curveBands) &&
				len(txn.CurveIndices) == len(st.curveIndices) &&
				len(txn.CurveSegs) == len(st.curveSegs) {
				curveSame = true
			} else {
				curveSame = false
				curveAppendOnly = true
			}
		} else {
			curveSame = false
		}
	}
	curveCompat := curveSame || curveAppendOnly
	needMaterialize := !orderSame || (!sharedSame && !sharedInPlace) || !curveCompat

	prevCurveShapes, prevCurveBands, prevCurveIndices, prevCurveSegs := len(st.curveShapes), len(st.curveBands), len(st.curveIndices), len(st.curveSegs)
	if txn.HasCurveTable {
		if curveAppendOnly {
			if txn.CurveAppendOnly {
				st.curveShapes = append(st.curveShapes, txn.CurveShapes...)
				st.curveBands = append(st.curveBands, txn.CurveBands...)
				st.curveIndices = append(st.curveIndices, txn.CurveIndices...)
				st.curveSegs = append(st.curveSegs, txn.CurveSegs...)
			} else {
				st.curveShapes = append(st.curveShapes, txn.CurveShapes[prevCurveShapes:]...)
				st.curveBands = append(st.curveBands, txn.CurveBands[prevCurveBands:]...)
				st.curveIndices = append(st.curveIndices, txn.CurveIndices[prevCurveIndices:]...)
				st.curveSegs = append(st.curveSegs, txn.CurveSegs[prevCurveSegs:]...)
			}
		} else if !curveSame {
			st.curveShapes = append(st.curveShapes[:0], txn.CurveShapes...)
			st.curveBands = append(st.curveBands[:0], txn.CurveBands...)
			st.curveIndices = append(st.curveIndices[:0], txn.CurveIndices...)
			st.curveSegs = append(st.curveSegs[:0], txn.CurveSegs...)
		}
		st.curveTableEpoch = txn.CurveTableEpoch
		st.curveCompactEpoch = txn.CurveCompactEpoch
		st.hasCurveTable = len(st.curveShapes) > 0
	} else if txn.FullReplace {
		st.hasCurveTable = false
		st.curveTableEpoch = 0
		st.curveCompactEpoch = 0
	}
	if !sharedSame && work.StoreVersion != 0 && !txn.FullDamage && txn.HasExplicitDamage && txn.HasSharedXFs {
		st.recordSharedXFDamage(work, meta, txn)
	}
	if txn.HasSharedXFs {
		if !sharedSame {
			st.sharedXFs, txn.Transforms = txn.Transforms, st.sharedXFs[:0]
			st.sharedXFNodes, txn.TransformNodes = txn.TransformNodes, st.sharedXFNodes[:0]
			st.sharedClips, txn.Clips = txn.Clips, st.sharedClips[:0]
		}
		if sharedInPlace {
			for i, xf := range st.sharedXFs {
				node := st.sharedXFNodeAt(i)
				if work.Transforms[i] != xf || meta.TransformNodes[i] != node {
					work.Transforms[i] = xf
					meta.TransformNodes[i] = node
					work.MarkPoolDirty(scene.DirtyTrackTransforms, uint32(i), 1)
				}
			}
			for i, cl := range st.sharedClips {
				if work.Clips[i] != cl {
					work.Clips[i] = cl
					work.MarkPoolDirty(scene.DirtyTrackClips, uint32(i), 1)
				}
			}
			for _, segID := range st.order {
				if seg := st.byID[segID]; seg != nil {
					applySegTransforms(seg, work, meta, seg.globalBaseXF, false, true)
				}
			}
			syncAxisRectClipFlag(work)
		}
	} else if txn.FullReplace {
		st.sharedXFs = st.sharedXFs[:0]
		st.sharedXFNodes = st.sharedXFNodes[:0]
		st.sharedClips = st.sharedClips[:0]
	}
	osLayersChanged := false
	if txn.HasOSLayers {
		osLayersChanged = !slices.Equal(st.compositorLayers, txn.CompositorLayers) ||
			!slices.Equal(st.compositorClips, txn.CompositorClips) ||
			!slices.Equal(st.overlayLayers, txn.OverlayLayers) ||
			!driverOverlaysEqual(st.driverOverlays, txn.DriverOverlays)
		st.compositorLayers, txn.CompositorLayers = txn.CompositorLayers, st.compositorLayers[:0]
		st.compositorClips, txn.CompositorClips = txn.CompositorClips, st.compositorClips[:0]
		st.overlayLayers, txn.OverlayLayers = txn.OverlayLayers, st.overlayLayers[:0]
		st.overlayGeos, txn.OverlayGeos = txn.OverlayGeos, st.overlayGeos[:0]
		st.driverOverlays, txn.DriverOverlays = txn.DriverOverlays, st.driverOverlays[:0]
	} else if txn.FullReplace {
		osLayersChanged = len(st.compositorLayers) > 0 || len(st.overlayLayers) > 0 || len(st.driverOverlays) > 0
		st.compositorLayers = st.compositorLayers[:0]
		st.compositorClips = st.compositorClips[:0]
		st.overlayLayers = st.overlayLayers[:0]
		st.overlayGeos = st.overlayGeos[:0]
		st.driverOverlays = st.driverOverlays[:0]
	}
	if txn.HasAccessFocus {
		st.accessFocus = txn.AccessFocus
	}
	if txn.HasFocusState {
		st.focusedNode = txn.FocusedNode
		st.focusedGen = txn.FocusedGen
		st.focusVisible = txn.FocusVisible
	}
	if txn.LayoutWidth > 0 {
		st.layoutW = txn.LayoutWidth
	}
	if txn.LayoutHeight > 0 {
		st.layoutH = txn.LayoutHeight
	}
	if txn.Scale > 0 {
		st.scale = txn.Scale
	}
	if txn.FullReplace || txn.HasClearState || len(st.order) == 0 {
		st.clearColor = txn.ClearColor
		st.opaque = txn.Opaque
	}

	if txn.FullReplace {
		st.resetAll()
		for i := range txn.staged {
			ss := &txn.staged[i]
			if ss.id == 0 || ss.payload == nil {
				continue
			}
			seg := st.allocSeg(ss.id)
			seg.takePayload(ss.payload, ss.dynamic)
			st.byID[ss.id] = seg
		}
		if len(txn.Order) > 0 {
			for _, oe := range txn.Order {
				if seg := st.byID[oe.ID]; seg != nil {
					seg.globalBaseXF, seg.globalBaseClip = oe.BaseXF, oe.BaseClip
					st.order = append(st.order, oe.ID)
				}
			}
		} else {
			for i := range txn.staged {
				ss := &txn.staged[i]
				if ss.id != 0 {
					if seg := st.byID[ss.id]; seg != nil {
						seg.globalBaseXF, seg.globalBaseClip = seg.BaseXF, seg.BaseClip
					}
					st.order = append(st.order, ss.id)
				}
			}
		}
		st.materializeFrom(0, txn.Gen, work, meta, hitIdx, access, false, txn.HasAccessFocus, false)
		st.resolvePendingLocalDamage()
		st.applyTxnDirty(dirty, txn, true)
		st.recordStagedLocalDamage(txn)
		res.AnyChange, res.FullMaterialize, res.StructuralBindsDiff, res.HitsChanged, res.DropTargetsChanged, res.AccessChanged = true, true, true, true, true, true
		return res
	}

	for _, id := range txn.Deletes {
		if seg := st.byID[id]; seg != nil {
			if !txn.FullDamage && txn.HasExplicitDamage && seg.inOrder {
				st.recordRangeDamage(work, seg.itemStart, seg.itemEnd, true)
			}
			delete(st.byID, id)
			st.freeSeg(seg)
			needMaterialize = true
		}
	}

	var accessChanged, hitsChanged, dropsChanged, bindsChanged, sceneFlagsChanged bool
	pendingNewMetrics := 0
	for i := range txn.staged {
		ss := &txn.staged[i]
		if ss.id == 0 || ss.payload == nil {
			continue
		}
		p := ss.payload
		pendingNewMetrics += len(p.GlyphMetrics)
		seg := st.byID[ss.id]
		if seg == nil {
			seg = st.allocSeg(ss.id)
			st.byID[ss.id] = seg
			needMaterialize = true
			if len(p.AccessNodes) > 0 {
				accessChanged = true
			}
			if len(p.Hits) > 0 {
				hitsChanged = true
			}
			if len(p.DropTargets) > 0 {
				dropsChanged = true
			}
			if len(p.ChannelBinds) > 0 || len(p.AnimNodes) > 0 {
				bindsChanged = true
			}
		} else {
			if seg.inOrder {
				recordItemDmg := !txn.FullDamage && txn.HasExplicitDamage && len(ss.localDamage) == 0
				ic, gc, pc := st.collectSegItemDamage(work, seg, p, recordItemDmg)
				seg.itemsChanged, seg.glyphsChanged, seg.paramsChanged = ic, gc, pc
				if seg.HasImages != p.HasImages || seg.HasCustom != p.HasCustom {
					sceneFlagsChanged = true
				}
				canPatch := st.canPatchInPlace(seg, p)
				seg.touchedInBatch = true
				seg.canPrefixPatch = canPatch
				if !canPatch {
					seg.needsHeadroom = true
					needMaterialize = true
				}
			}
			if len(seg.AccessNodes) != len(p.AccessNodes) {
				accessChanged = true
			}
			if len(seg.Hits) > 0 || len(p.Hits) > 0 {
				hitsChanged = true
			}
			if len(seg.DropTargets) > 0 || len(p.DropTargets) > 0 {
				dropsChanged = true
			}
			if len(seg.ChannelBinds) > 0 || len(p.ChannelBinds) > 0 || len(seg.AnimNodes) > 0 || len(p.AnimNodes) > 0 {
				bindsChanged = true
			}
		}
		seg.takePayload(p, ss.dynamic)
	}

	forceMetricCompact := len(work.GlyphMetrics) >= 60000 || len(work.GlyphMetrics)+pendingNewMetrics >= 65500
	if forceMetricCompact && len(st.order) > 0 {
		needMaterialize = true
	}

	if needMaterialize {
		prefixLen := 0
		if !txn.FullReplace && !forceMetricCompact && work.StoreVersion != 0 && (sharedSame || sharedInPlace) && curveCompat && len(st.order) > 0 {
			switch {
			case len(txn.Order) > 0:
				limit := min(len(st.order), len(txn.Order))
				for prefixLen < limit {
					oe := txn.Order[prefixLen]
					if oe.ID != st.order[prefixLen] {
						break
					}
					seg := st.byID[oe.ID]
					if seg == nil || !seg.inOrder || !seg.endCursorsValid ||
						oe.BaseXF != seg.globalBaseXF || oe.BaseClip != seg.globalBaseClip ||
						(seg.touchedInBatch && !seg.canPrefixPatch) {
						break
					}
					prefixLen++
				}
			default:
				for prefixLen < len(st.order) {
					seg := st.byID[st.order[prefixLen]]
					if seg == nil || !seg.inOrder || !seg.endCursorsValid || (seg.touchedInBatch && !seg.canPrefixPatch) {
						break
					}
					prefixLen++
				}
			}
		}

		st.oldOrderScratch = append(st.oldOrderScratch[:0], st.order...)
		if len(txn.Order) > 0 {
			newOrder := st.order[:0]
			for _, oe := range txn.Order {
				if seg := st.byID[oe.ID]; seg != nil {
					seg.inNewOrder = true
					seg.tailMoved = oe.BaseXF != seg.globalBaseXF || oe.BaseClip != seg.globalBaseClip
					seg.globalBaseXF, seg.globalBaseClip = oe.BaseXF, oe.BaseClip
					newOrder = append(newOrder, oe.ID)
				}
			}
			st.order = newOrder
		} else {
			if len(txn.Deletes) > 0 {
				kept := st.order[:0]
				for _, id := range st.order {
					if st.byID[id] != nil {
						kept = append(kept, id)
					}
				}
				st.order = kept
			}
			for _, id := range st.order {
				if seg := st.byID[id]; seg != nil {
					seg.inNewOrder = true
					seg.tailMoved = false
				}
			}
		}
		if prefixLen > len(st.order) {
			prefixLen = len(st.order)
		}
		explicitLocalDmg := !txn.FullReplace && txn.HasExplicitDamage && !txn.FullDamage
		if sharedInPlace && explicitLocalDmg {
			st.flushSharedMovedDamage(work, st.order[:prefixLen], true)
		}
		bindsDiff, hitsDiff, dropsDiff, accessDiff := st.materializeFrom(prefixLen, txn.Gen, work, meta, hitIdx, access, explicitLocalDmg, txn.HasAccessFocus, accumulate)
		if prefixLen > 0 && curveAppendOnly {
			st.appendCurveTableToWork(work, prevCurveShapes, prevCurveBands, prevCurveIndices, prevCurveSegs)
		}
		if sharedInPlace && prefixLen > 0 {
			syncAxisRectClipFlag(work)
		}
		st.resolvePendingLocalDamage()
		st.applyTxnDirty(dirty, txn, true)
		st.recordStagedLocalDamage(txn)
		st.clearTxnSegFlags(txn, true)
		res.AnyChange = true
		res.FullMaterialize = prefixLen == 0
		res.StructuralBindsDiff = prefixLen == 0 || bindsDiff || sharedInPlace || len(st.order) != len(st.oldOrderScratch) || len(st.order) > prefixLen || len(st.compositorLayers) > 0
		res.HitsChanged = hitsDiff || (prefixLen == 0 && len(meta.Hits) > 0) || hitsChanged || len(st.order) != len(st.oldOrderScratch)
		res.DropTargetsChanged = dropsDiff || prefixLen == 0 || dropsChanged || len(st.order) != len(st.oldOrderScratch)
		res.AccessChanged = accessDiff || (prefixLen == 0 && len(meta.AccessNodes) > 0) || accessChanged || len(st.order) != len(st.oldOrderScratch)
		return res
	}
	if sharedInPlace {
		st.flushSharedMovedDamage(work, st.order, !txn.FullDamage && txn.HasExplicitDamage)
	}
	st.clearTxnSegFlags(txn, false)

	// In-place patch fast path: mutate only dirty segment slot ranges.
	if !accumulate {
		work.DirtyItemRanges = work.DirtyItemRanges[:0]
		work.DirtyGlyphRanges = work.DirtyGlyphRanges[:0]
		work.FullPoolDirty = false
		work.Patches = work.Patches[:0]
	}
	meta.SnapGen = txn.Gen
	work.SnapGen = txn.Gen
	work.LayoutWidth = st.layoutW
	work.LayoutHeight = st.layoutH
	work.Scale = max(st.scale, 1)
	hitsChanged = false
	dropsChanged = false
	bindsChanged = sharedInPlace
	if txn.HasOSLayers && (osLayersChanged || len(work.CompositorLayers) != len(st.compositorLayers)) {
		st.syncOSLayers(work, meta)
		if len(st.compositorLayers) > 0 {
			bindsChanged = true
		}
	}
	if txn.HasAccessFocus && meta.AccessFocus != st.accessFocus {
		meta.AccessFocus = st.accessFocus
		accessChanged = true
	}
	if txn.HasFocusState {
		meta.FocusedNode = st.focusedNode
		meta.FocusedGen = st.focusedGen
		meta.FocusVisible = st.focusVisible
	}

	for i := range txn.staged {
		ss := &txn.staged[i]
		if ss.id == 0 {
			continue
		}
		seg := st.byID[ss.id]
		if seg == nil || !seg.inOrder {
			continue
		}
		bindsDiff, hitsDiff, dropsDiff, accessDiff := st.patchSegmentInPlace(seg, work, meta)
		bindsChanged = bindsChanged || bindsDiff
		hitsChanged = hitsChanged || hitsDiff
		dropsChanged = dropsChanged || dropsDiff
		accessChanged = accessChanged || accessDiff
	}
	if sceneFlagsChanged {
		st.syncSceneFlags(work, len(st.order))
	}

	st.version++
	work.StoreVersion = st.version
	if curveAppendOnly {
		st.appendCurveTableToWork(work, prevCurveShapes, prevCurveBands, prevCurveIndices, prevCurveSegs)
	} else {
		work.CurveVersion = st.curveVersion
		work.CurveCompactEpoch = st.curveCompactEpoch
	}
	work.MetricVersion = st.metricVersion
	work.BrushVersion = st.brushVersion

	st.resolvePendingLocalDamage()
	st.applyTxnDirty(dirty, txn, false)
	if hitsChanged && hitIdx != nil {
		hitIdx.Load(meta.Hits)
	}
	if accessChanged && access != nil {
		st.rebuildAccess(meta, access)
	}
	res.AnyChange = len(txn.staged) > 0 || txn.FullDamage || osLayersChanged || sharedInPlace || curveAppendOnly
	st.recordStagedLocalDamage(txn)
	res.StructuralBindsDiff = bindsChanged
	res.HitsChanged = hitsChanged
	res.DropTargetsChanged = dropsChanged
	res.AccessChanged = accessChanged
	return res
}

func (st *SceneStore) appendCurveTableToWork(work *scene.GPUScene, prevShapes, prevBands, prevIndices, prevSegs int) {
	if st.hasCurveTable && len(st.curveShapes) > 1 {
		if len(work.CurveShapes) == prevShapes && len(work.CurveBands) == prevBands &&
			len(work.CurveIndices) == prevIndices && len(work.CurveSegs) == prevSegs {
			work.CurveShapes = append(work.CurveShapes, st.curveShapes[prevShapes:]...)
			work.CurveBands = append(work.CurveBands, st.curveBands[prevBands:]...)
			work.CurveIndices = append(work.CurveIndices, st.curveIndices[prevIndices:]...)
			work.CurveSegs = append(work.CurveSegs, st.curveSegs[prevSegs:]...)
		} else {
			work.CurveShapes = append(work.CurveShapes[:0], st.curveShapes...)
			work.CurveBands = append(work.CurveBands[:0], st.curveBands...)
			work.CurveIndices = append(work.CurveIndices[:0], st.curveIndices...)
			work.CurveSegs = append(work.CurveSegs[:0], st.curveSegs...)
		}
	}
	st.curveVersion++
	work.CurveVersion = st.curveVersion
	work.CurveCompactEpoch = st.curveCompactEpoch
}

func remapCurveItem(it *scene.Item, remap []uint16) (changed, stale bool) {
	if k, _, _ := scene.UnpackItemKind(it.Kind); k != scene.KindCurve {
		return false, false
	}
	oldID := int(math.Float32bits(it.Param[0]))
	if oldID <= 0 || oldID >= len(remap) {
		return false, true
	}
	newID := remap[oldID]
	if newID == 0 {
		return false, true
	}
	if newID != uint16(oldID) {
		it.Param[0] = math.Float32frombits(uint32(newID))
		return true, false
	}
	return false, false
}

func remapCurveItems(items []scene.Item, remap []uint16) (changed bool) {
	for i := range items {
		if c, _ := remapCurveItem(&items[i], remap); c {
			changed = true
		}
	}
	return changed
}

// ApplyCompactedCurves updates stored and materialized curve tables and remaps all live
// KindCurve shape IDs in-place after CurveTable.CompactMarked, avoiding full UI re-emit.
// Any out-of-order retained segments referencing reclaimed curve IDs are evicted and returned.
func (st *SceneStore) ApplyCompactedCurves(
	remap []uint16,
	shapes []scene.CurveShapeGPU,
	bands []scene.CurveBandGPU,
	indices []uint32,
	segs []scene.CurveSegGPU,
	curveVer, compactEpoch uint64,
	work *scene.GPUScene,
) []SegmentID {
	if st == nil || work == nil {
		return nil
	}
	itemsRemapped := remapCurveItems(work.Items, remap)
	for i := range work.Patches {
		_, _ = remapCurveItem(&work.Patches[i].Item, remap)
	}

	var evicted []SegmentID
	for id, seg := range st.byID {
		if seg == nil || len(seg.Items) == 0 {
			continue
		}
		if seg.inOrder {
			remapCurveItems(seg.Items, remap)
			continue
		}
		stale := false
		for i := range seg.Items {
			if k, _, _ := scene.UnpackItemKind(seg.Items[i].Kind); k == scene.KindCurve {
				oldID := int(math.Float32bits(seg.Items[i].Param[0]))
				if oldID <= 0 || oldID >= len(remap) || remap[oldID] == 0 {
					stale = true
					break
				}
			}
		}
		if stale {
			delete(st.byID, id)
			st.freeSeg(seg)
			evicted = append(evicted, id)
			continue
		}
		remapCurveItems(seg.Items, remap)
	}

	if len(shapes) > 1 {
		st.curveShapes = append(st.curveShapes[:0], shapes...)
		st.curveBands = append(st.curveBands[:0], bands...)
		st.curveIndices = append(st.curveIndices[:0], indices...)
		st.curveSegs = append(st.curveSegs[:0], segs...)
		st.hasCurveTable = true
		work.CurveShapes = append(work.CurveShapes[:0], st.curveShapes...)
		work.CurveBands = append(work.CurveBands[:0], st.curveBands...)
		work.CurveIndices = append(work.CurveIndices[:0], st.curveIndices...)
		work.CurveSegs = append(work.CurveSegs[:0], st.curveSegs...)
	} else {
		st.curveShapes = st.curveShapes[:0]
		st.curveBands = st.curveBands[:0]
		st.curveIndices = st.curveIndices[:0]
		st.curveSegs = st.curveSegs[:0]
		st.hasCurveTable = false
		work.CurveShapes = work.CurveShapes[:0]
		work.CurveBands = work.CurveBands[:0]
		work.CurveIndices = work.CurveIndices[:0]
		work.CurveSegs = work.CurveSegs[:0]
	}
	st.curveTableEpoch = curveVer
	st.curveCompactEpoch = compactEpoch
	st.curveVersion++
	work.CurveVersion = st.curveVersion
	work.CurveCompactEpoch = compactEpoch
	if itemsRemapped {
		st.version++
		work.StoreVersion = st.version
		work.FullPoolDirty = true
	}
	return evicted
}

func (st *SceneStore) clearTxnSegFlags(txn *SceneTxn, clearOrderFlags bool) {
	for i := range txn.staged {
		if seg := st.byID[txn.staged[i].id]; seg != nil {
			seg.touchedInBatch = false
			seg.canPrefixPatch = false
		}
	}
	if !clearOrderFlags {
		return
	}
	for _, list := range [2][]SegmentID{st.oldOrderScratch, st.order} {
		for _, id := range list {
			if seg := st.byID[id]; seg != nil {
				seg.inNewOrder = false
				seg.tailMoved = false
				seg.sharedMoved = false
				seg.wasInOrderBefore = false
			}
		}
	}
}

func (st *SceneStore) sharedXFNodeAt(i int) TransformNode {
	if len(st.sharedXFNodes) == len(st.sharedXFs) {
		return st.sharedXFNodes[i]
	}
	return TransformNodeFromGPU(st.sharedXFs[i], false)
}

func (st *SceneStore) syncOSLayers(work *scene.GPUScene, meta *SceneMeta) {
	work.CompositorLayers = append(work.CompositorLayers[:0], st.compositorLayers...)
	meta.CompositorClips = append(meta.CompositorClips[:0], st.compositorClips...)
	work.OverlayLayers = append(work.OverlayLayers[:0], st.overlayLayers...)
	meta.OverlayGeos = append(meta.OverlayGeos[:0], st.overlayGeos...)
	meta.DriverOverlays = append(meta.DriverOverlays[:0], st.driverOverlays...)
}

const segItemSceneFlags = scene.SceneFlagHasImages | scene.SceneFlagHasCustom

func (st *SceneStore) syncSceneFlags(work *scene.GPUScene, count int) {
	var cum uint8
	for _, id := range st.order[:count] {
		seg := st.byID[id]
		if seg == nil {
			continue
		}
		if seg.HasImages {
			cum |= scene.SceneFlagHasImages
		}
		if seg.HasCustom {
			cum |= scene.SceneFlagHasCustom
		}
		seg.endSceneFlags = (seg.endSceneFlags &^ segItemSceneFlags) | cum
	}
	work.SceneFlags = (work.SceneFlags &^ segItemSceneFlags) | cum
}

func syncAxisRectClipFlag(work *scene.GPUScene) {
	for i := range work.Clips {
		if work.Clips[i].Flags&uint32(scene.ClipFlagAxisRect) != 0 {
			work.SceneFlags |= scene.SceneFlagHasAxisRectClips
			return
		}
	}
	work.SceneFlags &^= scene.SceneFlagHasAxisRectClips
}

func (st *SceneStore) flushSharedMovedDamage(work *scene.GPUScene, ids []SegmentID, recordDmg bool) {
	for _, id := range ids {
		if seg := st.byID[id]; seg != nil && seg.sharedMoved {
			if recordDmg {
				st.recordSharedSegDamage(work, seg, false)
			}
			seg.sharedMoved = false
		}
	}
}

func (st *SceneStore) rebuildAccess(meta *SceneMeta, access *AccessSync) {
	access.Sync(meta.AccessNodes, meta.AccessGeos, meta.AccessFocus)
}

func driverOverlaysEqual(a, b []scene.DriverOverlayLayer) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Rect != b[i].Rect || a[i].CornerRadius != b[i].CornerRadius ||
			a[i].Color != b[i].Color || a[i].Opacity != b[i].Opacity ||
			a[i].AnchorX != b[i].AnchorX || a[i].AnchorY != b[i].AnchorY ||
			a[i].TranslateX != b[i].TranslateX || a[i].TranslateY != b[i].TranslateY ||
			a[i].ScaleX != b[i].ScaleX || a[i].ScaleY != b[i].ScaleY || a[i].Rotate != b[i].Rotate ||
			a[i].ZOrder != b[i].ZOrder || a[i].XFIdx != b[i].XFIdx ||
			a[i].HasClip != b[i].HasClip || a[i].ClipRect != b[i].ClipRect || a[i].ClipRadius != b[i].ClipRadius ||
			!slices.Equal(a[i].Anims, b[i].Anims) {
			return false
		}
	}
	return true
}
