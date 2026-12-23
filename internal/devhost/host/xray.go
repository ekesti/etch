package host

import (
	"fmt"
	"sync"
	"sync/atomic"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

const xrayRingCap = 12

type xrayCapture struct {
	id      uint64
	tsNS    int64
	summary ctl.FrameCaptureSummary
	pkt     proto.FramePacket
	plan    gpu.RDGPlan
}

// xrayStore keeps a bounded ring buffer of captured L0 GPUScene + RDGPlan frames
// for zero-overhead on-demand inspection and scrubbing in Process A.
type xrayStore struct {
	armed       atomic.Bool
	userCleared atomic.Bool

	mu     sync.RWMutex
	nextID uint64
	ring   [xrayRingCap]xrayCapture
	head   int
	count  int
}

func newXrayStore() *xrayStore { return &xrayStore{} }

func (x *xrayStore) armCapture() {
	if x == nil {
		return
	}
	x.userCleared.Store(false)
	x.armed.Store(true)
}

func (x *xrayStore) maybeCaptureOnMain(pkt *proto.FramePacket, plan *gpu.RDGPlan, tsNS int64) bool {
	if x == nil || pkt == nil || !x.armed.Load() {
		return false
	}
	if !x.armed.Swap(false) {
		return false
	}
	x.capture(pkt, plan, tsNS)
	return true
}

func (x *xrayStore) capture(pkt *proto.FramePacket, plan *gpu.RDGPlan, tsNS int64) ctl.FrameCaptureSummary {
	x.userCleared.Store(false)
	x.mu.Lock()
	defer x.mu.Unlock()

	x.nextID++
	id := x.nextID
	slot := &x.ring[x.head]
	slot.id = id
	slot.tsNS = tsNS
	deepCopyFramePacket(&slot.pkt, pkt)
	copyRDGPlan(&slot.plan, plan)
	slot.summary = buildCaptureSummary(id, tsNS, &slot.pkt, &slot.plan)

	x.head = (x.head + 1) % xrayRingCap
	if x.count < xrayRingCap {
		x.count++
	}
	return slot.summary
}

func (x *xrayStore) last() (ctl.FrameCaptureSummary, bool) {
	if x == nil {
		return ctl.FrameCaptureSummary{}, false
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.count == 0 {
		return ctl.FrameCaptureSummary{}, false
	}
	idx := (x.head - 1 + xrayRingCap) % xrayRingCap
	return x.ring[idx].summary, true
}

func (x *xrayStore) list() []ctl.FrameCaptureSummary {
	if x == nil {
		return nil
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.count == 0 {
		return []ctl.FrameCaptureSummary{}
	}
	out := make([]ctl.FrameCaptureSummary, 0, x.count)
	start := (x.head - x.count + xrayRingCap) % xrayRingCap
	for i := 0; i < x.count; i++ {
		idx := (start + i) % xrayRingCap
		out = append(out, x.ring[idx].summary)
	}
	return out
}

func (x *xrayStore) clear() {
	if x == nil {
		return
	}
	x.userCleared.Store(true)
	x.armed.Store(false)
	x.mu.Lock()
	x.head = 0
	x.count = 0
	for i := range x.ring {
		x.ring[i].id = 0
		x.ring[i].summary = ctl.FrameCaptureSummary{}
		x.ring[i].pkt.Reset()
		x.ring[i].plan.Reset()
	}
	x.mu.Unlock()
}

func (x *xrayStore) resetForReload() {
	if x == nil {
		return
	}
	x.clear()
	x.userCleared.Store(false)
}

func (x *xrayStore) findSlotLocked(id uint64) (*xrayCapture, bool) {
	if x.count == 0 {
		return nil, false
	}
	if id == 0 {
		return &x.ring[(x.head-1+xrayRingCap)%xrayRingCap], true
	}
	start := (x.head - x.count + xrayRingCap) % xrayRingCap
	for i := 0; i < x.count; i++ {
		idx := (start + i) % xrayRingCap
		if x.ring[idx].id == id {
			return &x.ring[idx], true
		}
	}
	return nil, false
}

func (x *xrayStore) dumpByID(id uint64) (ctl.FrameCaptureDump, bool) {
	if x == nil {
		return ctl.FrameCaptureDump{}, false
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	slot, ok := x.findSlotLocked(id)
	if !ok {
		return ctl.FrameCaptureDump{}, false
	}
	return buildCaptureDump(slot.summary, &slot.pkt, &slot.plan), true
}

func (x *xrayStore) packetByID(id uint64, dst *proto.FramePacket) (uint64, bool) {
	if x == nil || dst == nil {
		return 0, false
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	slot, ok := x.findSlotLocked(id)
	if !ok {
		return 0, false
	}
	deepCopyFramePacket(dst, &slot.pkt)
	return slot.id, true
}

func (x *xrayStore) latestPacket(dst *proto.FramePacket) bool {
	if x == nil || dst == nil {
		return false
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.count == 0 {
		return false
	}
	idx := (x.head - 1 + xrayRingCap) % xrayRingCap
	deepCopyFramePacket(dst, &x.ring[idx].pkt)
	return true
}

func copyRDGPlan(dst, src *gpu.RDGPlan) {
	if dst == nil {
		return
	}
	if src == nil {
		dst.Reset()
		return
	}
	dst.Mode = src.Mode
	dst.CullMode = src.CullMode
	dst.ScratchBytesUsed = src.ScratchBytesUsed
	dst.Targets = append(dst.Targets[:0], src.Targets...)
	dst.Passes = append(dst.Passes[:0], src.Passes...)
}

func deepCopyScene(dst, src *scene.GPUScene) {
	if dst == nil {
		return
	}
	if src == nil {
		dst.Reset()
		return
	}
	dst.SnapGen = src.SnapGen
	dst.StoreVersion = src.StoreVersion
	dst.CurveVersion = src.CurveVersion
	dst.CurveCompactEpoch = src.CurveCompactEpoch
	dst.MetricVersion = src.MetricVersion
	dst.BrushVersion = src.BrushVersion
	dst.LayoutWidth = src.LayoutWidth
	dst.LayoutHeight = src.LayoutHeight
	dst.Scale = src.Scale
	dst.ClearColor = src.ClearColor
	dst.SceneFlags = src.SceneFlags
	dst.FullPoolDirty = src.FullPoolDirty
	dst.DirtyTracked = src.DirtyTracked
	dst.PoolEpoch = src.PoolEpoch

	dst.Items = append(dst.Items[:0], src.Items...)
	dst.Bounds = append(dst.Bounds[:0], src.Bounds...)
	dst.Params = append(dst.Params[:0], src.Params...)
	dst.Transforms = append(dst.Transforms[:0], src.Transforms...)
	dst.Clips = append(dst.Clips[:0], src.Clips...)
	dst.Glyphs = append(dst.Glyphs[:0], src.Glyphs...)
	dst.GlyphMetrics = append(dst.GlyphMetrics[:0], src.GlyphMetrics...)
	dst.CurveShapes = append(dst.CurveShapes[:0], src.CurveShapes...)
	dst.CurveBands = append(dst.CurveBands[:0], src.CurveBands...)
	dst.CurveIndices = append(dst.CurveIndices[:0], src.CurveIndices...)
	dst.CurveSegs = append(dst.CurveSegs[:0], src.CurveSegs...)
	dst.Brushes = append(dst.Brushes[:0], src.Brushes...)
	dst.GradStops = append(dst.GradStops[:0], src.GradStops...)
	dst.CustomBindings = append(dst.CustomBindings[:0], src.CustomBindings...)
	dst.Patches = append(dst.Patches[:0], src.Patches...)
	dst.DirtyItemRanges = append(dst.DirtyItemRanges[:0], src.DirtyItemRanges...)
	dst.DirtyGlyphRanges = append(dst.DirtyGlyphRanges[:0], src.DirtyGlyphRanges...)
	dst.DirtyParamRanges = append(dst.DirtyParamRanges[:0], src.DirtyParamRanges...)
	dst.DirtyTransformRanges = append(dst.DirtyTransformRanges[:0], src.DirtyTransformRanges...)
	dst.DirtyClipRanges = append(dst.DirtyClipRanges[:0], src.DirtyClipRanges...)
	dst.Spans = append(dst.Spans[:0], src.Spans...)
	dst.LayerOps = append(dst.LayerOps[:0], src.LayerOps...)
	dst.DirtyRects = append(dst.DirtyRects[:0], src.DirtyRects...)
	dst.CompositorLayers = append(dst.CompositorLayers[:0], src.CompositorLayers...)
	dst.OverlayLayers = append(dst.OverlayLayers[:0], src.OverlayLayers...)
	dst.Anchors = append(dst.Anchors[:0], src.Anchors...)
}

func deepCopyFramePacket(dst, src *proto.FramePacket) {
	if dst == nil {
		return
	}
	if src == nil {
		dst.Reset()
		return
	}
	dst.Header = src.Header
	deepCopyScene(&dst.Scene, &src.Scene)
	dst.Telemetry = src.Telemetry
	dst.Telemetry.Channels = append([]proto.ChannelSample(nil), src.Telemetry.Channels...)
	dst.DevItemToNode = append(dst.DevItemToNode[:0], src.DevItemToNode...)
	dst.Release = src.Release
	dst.Resources.Reset()
}

func buildCaptureSummary(id uint64, tsNS int64, pkt *proto.FramePacket, plan *gpu.RDGPlan) ctl.FrameCaptureSummary {
	sum := ctl.FrameCaptureSummary{
		CaptureID:   id,
		TimestampNS: tsNS,
	}
	if pkt == nil {
		return sum
	}
	sc := &pkt.Scene
	scale := sc.Scale
	if scale <= 0 {
		scale = 1
	}
	sum.FrameSeq = pkt.Header.FrameSeq
	sum.ClientTimestampNS = pkt.Header.TimestampNS
	sum.Viewport = [2]int{int(sc.LayoutWidth + 0.5), int(sc.LayoutHeight + 0.5)}
	sum.Scale = scale
	sum.ItemCount = len(sc.Items)
	sum.ParamCount = len(sc.Params)
	sum.TransformCount = len(sc.Transforms)
	sum.ClipCount = len(sc.Clips)
	sum.GlyphCount = len(sc.Glyphs)
	sum.LayerOpCount = len(sc.LayerOps)
	sum.SpanCount = len(sc.Spans)
	sum.DamageRects = len(sc.DirtyRects)
	sum.FullDamage = len(sc.DirtyRects) == 0
	for i := range sc.Spans {
		if sc.Spans[i].DepthBiasPassA {
			sum.EarlyZPrims += int(sc.Spans[i].ItemCount)
		}
	}
	if plan != nil {
		sum.PassCount = len(plan.Passes)
		sum.ScratchRTBytes = uint64(plan.ScratchBytesUsed)
		if plan.CullMode == scene.CullGPU {
			sum.CullMode = "gpu"
		} else {
			sum.CullMode = "cpu"
		}
		if plan.Mode == gpu.RDGLowerIMRL2Scratch {
			sum.RDGMode = "imr_l2_scratch"
		} else {
			sum.RDGMode = "tbdr_memoryless"
		}
		if sc.LayoutWidth > 0 && sc.LayoutHeight > 0 && len(sc.DirtyRects) > 0 {
			var area float64
			for _, dr := range sc.DirtyRects {
				if dr.W > 0 && dr.H > 0 {
					area += dr.W * dr.H
				}
			}
			sum.DirtyAreaFrac = float32(area / float64(sc.LayoutWidth*sc.LayoutHeight))
		}
	}
	return sum
}

func buildCaptureDump(sum ctl.FrameCaptureSummary, pkt *proto.FramePacket, plan *gpu.RDGPlan) ctl.FrameCaptureDump {
	out := ctl.FrameCaptureDump{Summary: sum}
	if pkt == nil {
		return out
	}
	sc := &pkt.Scene
	for i, sp := range sc.Spans {
		out.Spans = append(out.Spans, ctl.FrameCaptureSpan{
			Index:          i,
			LayerOpIdx:     sp.LayerOpIdx,
			FirstItem:      sp.FirstItem,
			ItemCount:      sp.ItemCount,
			DepthBiasPassA: sp.DepthBiasPassA,
			Bounds:         ctl.Rect{X: float32(sp.Bounds.X), Y: float32(sp.Bounds.Y), W: float32(sp.Bounds.W), H: float32(sp.Bounds.H)},
		})
	}
	if plan != nil {
		out.Passes = make([]ctl.RDGPassSummary, 0, len(plan.Passes))
		for i, p := range plan.Passes {
			ps := ctl.RDGPassSummary{
				Index:     i,
				Kind:      rdgPassKindName(p.Kind),
				SpanStart: p.SpanStart,
				SpanCount: p.SpanCount,
			}
			if p.TargetIdx >= 0 && int(p.TargetIdx) < len(plan.Targets) {
				t := plan.Targets[p.TargetIdx]
				ps.TargetW = t.Width
				ps.TargetH = t.Height
				ps.Memoryless = t.Memoryless
			}
			out.Passes = append(out.Passes, ps)
		}
	}
	maxItems := min(len(sc.Items), 2048)
	out.Items = make([]ctl.FrameCaptureItem, 0, maxItems)
	for i := 0; i < maxItems; i++ {
		it := sc.Items[i]
		kind, aux, _ := scene.UnpackItemKind(it.Kind)
		xfIdx, _ := scene.UnpackXFFlags(it.XFFlags)
		var nid uint64
		if i < len(pkt.DevItemToNode) {
			nid = pkt.DevItemToNode[i]
		}
		var b geom.RectF
		if i < len(sc.Bounds) && int(xfIdx) < len(sc.Transforms) {
			cb := sc.Bounds[i]
			lr := geom.RectF{X: float64(cb.LX0), Y: float64(cb.LY0), W: float64(cb.LX1 - cb.LX0), H: float64(cb.LY1 - cb.LY0)}
			if sr, ok := scene.ProjectRectH(sc.Transforms[xfIdx], lr); ok {
				b = sr
			}
		}
		if b.W <= 0 || b.H <= 0 {
			lr := geom.RectF{X: float64(it.Geom[0]), Y: float32to64(it.Geom[1]), W: float64(it.Geom[2]), H: float64(it.Geom[3])}
			if int(xfIdx) < len(sc.Transforms) {
				if sr, ok := scene.ProjectRectH(sc.Transforms[xfIdx], lr); ok {
					b = sr
				} else {
					b = lr
				}
			} else {
				b = lr
			}
		}
		out.Items = append(out.Items, ctl.FrameCaptureItem{
			Index:   i,
			Kind:    itemKindName(kind),
			Aux:     uint16(aux),
			ClipIdx: it.ClipIdx,
			XFIdx:   xfIdx,
			NodeID:  nid,
			Bounds:  ctl.Rect{X: float32(b.X), Y: float32(b.Y), W: float32(b.W), H: float32(b.H)},
			Opacity: it.Color0[3],
		})
	}
	return out
}

func float32to64(v float32) float64 { return float64(v) }

func rdgPassKindName(k gpu.RDGPassKind) string {
	switch k {
	case gpu.RDGPassGPUCull:
		return "gpu_cull"
	case gpu.RDGPassMainRender:
		return "main_render"
	case gpu.RDGPassLayerPush:
		return "layer_push"
	case gpu.RDGPassLayerPop:
		return "layer_pop"
	case gpu.RDGPassScratchGroup:
		return "scratch_group"
	case gpu.RDGPassComputeROIBlur:
		return "roi_blur"
	case gpu.RDGPassExport:
		return "export"
	default:
		return fmt.Sprintf("pass(%d)", k)
	}
}

func itemKindName(k scene.ItemKind) string {
	switch k {
	case scene.KindRect:
		return "rect"
	case scene.KindGradient:
		return "gradient"
	case scene.KindShadow:
		return "shadow"
	case scene.KindGlyph:
		return "glyph"
	case scene.KindBezier:
		return "bezier"
	case scene.KindGlyphRun:
		return "glyph_run"
	case scene.KindCurve:
		return "curve"
	case scene.KindImage:
		return "image"
	case scene.KindCustom:
		return "custom"
	case scene.KindBackdrop:
		return "backdrop"
	default:
		return fmt.Sprintf("kind(%d)", k)
	}
}
