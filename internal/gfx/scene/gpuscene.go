package scene

import "ekesti.dev/etch/gfx/geom"

// LayerOpKind identifies a compositing, mask, effect, or export operation wrapping a span.
type LayerOpKind uint8

const (
	LayerOpPush LayerOpKind = iota
	LayerOpPop
	LayerOpMaskBegin
	LayerOpMaskEnd
	LayerOpEffect
	LayerOpExport
	LayerOpBackdrop
)

// LayerCacheFlags control opt-in L0 static offscreen layer caching on LayerOpPush.
const (
	LayerCacheScaled uint8 = 1 << 0
	LayerCacheBypass uint8 = 1 << 1
)

// LayerOpFlags control explicit RDG compilation semantics on LayerOp.
const (
	// LayerOpFlagStandalone marks a LayerOpEffect as a standalone ROI blur/effect
	// that does not open a layer scope and must not pair with an enclosing LayerOpPop.
	LayerOpFlagStandalone uint8 = 1 << 0
)

// LayerOp describes a pointer-free layer/mask/effect/export boundary in GPUScene.
type LayerOp struct {
	Kind          LayerOpKind
	Blend         BlendMode
	Mask          MaskMode
	ExportOnly    bool
	CacheFlags    uint8
	Flags         uint8
	ExportID      uint16
	EffectPad     uint16
	SpanIdx       uint32
	SpanCount     uint32
	Opacity       float32
	BlurRadius    float32
	ColorFilter   [4]float32
	ProgDir       [2]float32
	ProgStartFrac float32
	Bounds        geom.RectF
	CacheKey      uint64
	CacheGen      uint64
}

// SpanDesc partitions Items into contiguous z-ordered ranges separated by layer boundaries.
type SpanDesc struct {
	FirstItem      uint32
	ItemCount      uint32
	LayerOpIdx     int32
	Bounds         geom.RectF
	DepthBiasPassA bool
}

// OverlayLayer describes a pointer-free OS floating overlay candidate.
type OverlayLayer struct {
	ID         uint32
	ZOrder     int32
	Opacity    float32
	ClipRadius float32
	Flags      uint32
	Handle     uintptr
	Rect       geom.RectF
	Clip       geom.RectF
}

// AnchorDesc links a retained L1 anchor slot to a live GPUScene transform & clip.
type AnchorDesc struct {
	NodeID    uint64
	XFIdx     uint16
	_         uint16
	ClipIdx   int32
	LocalRect geom.RectF
	ZOrder    int32
	Visible   bool
}

// PoolRange identifies a contiguous slice [Start, Start+Count) inside a GPUScene pool.
type PoolRange struct {
	Start uint32
	Count uint32
}

// DirtyTrack* bits populate GPUScene.DirtyTracked. Each set bit is the producer's
// promise that the matching Dirty*Ranges slice lists EVERY element of that pool
// written since the previous published GPUScene (PoolEpoch-1). Pools whose bit is
// clear carry no promise and are uploaded in full by L0 every frame.
const (
	DirtyTrackTransforms uint8 = 1 << 0 // DirtyTransformRanges covers Transforms
	DirtyTrackClips      uint8 = 1 << 1 // DirtyClipRanges covers Clips
	DirtyTrackParams     uint8 = 1 << 2 // DirtyParamRanges covers Params
	DirtyTrackAll              = DirtyTrackTransforms | DirtyTrackClips | DirtyTrackParams
)

// Pool upload contract (single authority, L1 -> L0):
//
// Items / Bounds and PatchRec:
//   - The CPU pools are authoritative. Before publishing, L1 writes every slot
//     mutation in place: Items[p.Slot] (and Bounds[p.Slot]) already hold the
//     final values for every p in Patches; PatchClear means L1 zeroed both.
//   - Patches is the sparse per-publish list of slots mutated outside a
//     SceneStore commit (channel/hover/FLIP writes). p.Item mirrors
//     Items[p.Slot] for DevTools/X-ray/wire diagnostics only.
//   - L0 never re-applies PatchRec to CPU copies, never uploads the Patches
//     array, and never dispatches a GPU scatter kernel or the barrier it needs.
//     L0 copies Items[p.Slot] and Bounds[p.Slot] (regardless of p.Flags) into
//     each in-flight GPU slot buffer that has not yet observed the patch.
//   - DirtyItemRanges / DirtyGlyphRanges keep their StoreVersion-gated meaning
//     (SceneStore commits); FullPoolDirty forces a full re-upload of all pools.
//
// Transforms / Clips / Params:
//   - PoolEpoch is incremented by the producer exactly once per published
//     GPUScene that carries tracked ranges (0 = untracked). Dirty*Ranges for
//     tracked pools are reset at each epoch start and accumulate every write
//     made during that epoch, including appended tail elements.
//   - L0 keeps a per-in-flight-slot epoch and uploads the union of the ranges
//     of all epochs it missed. It falls back to a full upload of a pool when the
//     pool's bit is clear, FullPoolDirty is set, the pool length changed, the
//     slot buffer was (re)allocated, or the epoch chain has a gap (dropped
//     publish / epoch reset / more missed epochs than retained history).

// SceneFlags summarize static primitive kinds present in GPUScene so backends
// can skip linear scans when no images or custom materials exist.
const (
	SceneFlagHasImages        uint8 = 1 << 0
	SceneFlagHasCustom        uint8 = 1 << 1
	SceneFlagHasAxisRectClips uint8 = 1 << 2
)

// GPUScene holds the unified, pointer-free GPU pool state emitted per frame snapshot.
// Call Reset between frames to retain all backing slice capacities with zero allocations.
type GPUScene struct {
	SnapGen           uint64
	StoreVersion      uint64
	CurveVersion      uint64
	CurveCompactEpoch uint64
	MetricVersion     uint64
	BrushVersion      uint64
	LayoutWidth       float32
	LayoutHeight      float32
	Scale             float32
	ClearColor        [4]float32
	SceneFlags        uint8
	FullPoolDirty     bool
	DirtyTracked      uint8  // DirtyTrack* bits; see the pool upload contract above
	PoolEpoch         uint64 // per-publish epoch for DirtyTransform/Clip/ParamRanges

	Items                []Item
	Bounds               []CullBounds
	Params               []ParamEntry
	Transforms           []TransformGPU
	Clips                []ClipNode
	Glyphs               []GlyphInst
	GlyphMetrics         []GlyphMetric
	CurveShapes          []CurveShapeGPU
	CurveBands           []CurveBandGPU
	CurveIndices         []uint32
	CurveSegs            []CurveSegGPU
	Brushes              []BrushGPU
	GradStops            []GradientStopGPU
	CustomBindings       []CustomTexBinding
	Patches              []PatchRec
	DirtyItemRanges      []PoolRange
	DirtyGlyphRanges     []PoolRange
	DirtyParamRanges     []PoolRange
	DirtyTransformRanges []PoolRange
	DirtyClipRanges      []PoolRange
	Spans                []SpanDesc
	LayerOps             []LayerOp
	DirtyRects           []geom.RectF

	CompositorLayers []CompositorLayer
	OverlayLayers    []OverlayLayer
	Anchors          []AnchorDesc
}

// Reset clears all slices while retaining backing storage for 0-alloc snapshot reuse.
func (s *GPUScene) Reset() {
	s.SceneFlags = 0
	s.StoreVersion = 0
	s.CurveVersion = 0
	s.CurveCompactEpoch = 0
	s.MetricVersion = 0
	s.BrushVersion = 0
	s.FullPoolDirty = false
	s.DirtyTracked = 0 // PoolEpoch stays monotonic across Reset; untracked pools upload in full
	s.Items = s.Items[:0]
	s.Bounds = s.Bounds[:0]
	s.Params = s.Params[:0]
	s.Transforms = s.Transforms[:0]
	s.Clips = s.Clips[:0]
	s.Glyphs = s.Glyphs[:0]
	s.GlyphMetrics = s.GlyphMetrics[:0]
	s.CurveShapes = s.CurveShapes[:0]
	s.CurveBands = s.CurveBands[:0]
	s.CurveIndices = s.CurveIndices[:0]
	s.CurveSegs = s.CurveSegs[:0]
	s.Brushes = s.Brushes[:0]
	s.GradStops = s.GradStops[:0]
	s.CustomBindings = s.CustomBindings[:0]
	s.Patches = s.Patches[:0]
	s.DirtyItemRanges = s.DirtyItemRanges[:0]
	s.DirtyGlyphRanges = s.DirtyGlyphRanges[:0]
	s.DirtyParamRanges = s.DirtyParamRanges[:0]
	s.DirtyTransformRanges = s.DirtyTransformRanges[:0]
	s.DirtyClipRanges = s.DirtyClipRanges[:0]
	s.Spans = s.Spans[:0]
	s.LayerOps = s.LayerOps[:0]
	s.DirtyRects = s.DirtyRects[:0]
	s.CompositorLayers = s.CompositorLayers[:0]
	s.OverlayLayers = s.OverlayLayers[:0]
	s.Anchors = s.Anchors[:0]
}

// BeginPoolEpoch opens a new dirty-range accumulation window for one published
// GPUScene: it advances PoolEpoch, records which pools the producer tracks, and
// truncates DirtyTransformRanges / DirtyClipRanges / DirtyParamRanges.
func (s *GPUScene) BeginPoolEpoch(tracked uint8) {
	s.PoolEpoch++
	if s.PoolEpoch == 0 {
		s.PoolEpoch = 1
	}
	s.DirtyTracked = tracked & DirtyTrackAll
	s.DirtyTransformRanges = s.DirtyTransformRanges[:0]
	s.DirtyClipRanges = s.DirtyClipRanges[:0]
	s.DirtyParamRanges = s.DirtyParamRanges[:0]
}

// MarkPoolDirty records elements [start, start+count) of the pool selected by a
// single DirtyTrack* bit as written during the current PoolEpoch, coalescing with
// the previous range when they touch or overlap. It is allocation-free once the
// range slices have grown to their steady-state capacity.
func (s *GPUScene) MarkPoolDirty(pool uint8, start, count uint32) {
	if count == 0 {
		return
	}
	switch pool {
	case DirtyTrackTransforms:
		s.DirtyTransformRanges = AppendPoolRange(s.DirtyTransformRanges, start, count)
	case DirtyTrackClips:
		s.DirtyClipRanges = AppendPoolRange(s.DirtyClipRanges, start, count)
	case DirtyTrackParams:
		s.DirtyParamRanges = AppendPoolRange(s.DirtyParamRanges, start, count)
	}
}

// AppendPoolRange appends [start, start+count) to dst, merging it into the last
// range when the two are contiguous or overlapping.
func AppendPoolRange(dst []PoolRange, start, count uint32) []PoolRange {
	if count == 0 {
		return dst
	}
	if n := len(dst); n > 0 {
		last := &dst[n-1]
		lastEnd, end := last.Start+last.Count, start+count
		if start <= lastEnd && end >= last.Start {
			newStart := min(last.Start, start)
			last.Count = max(lastEnd, end) - newStart
			last.Start = newStart
			return dst
		}
	}
	return append(dst, PoolRange{Start: start, Count: count})
}
