package gpu

import (
	"structs"

	"ekesti.dev/etch/internal/gfx/scene"
)

// CullChunkSize is the maximum number of items culled by one compute threadgroup.
const CullChunkSize = 64

// CullSpanGPU is the 32-byte span descriptor consumed by the cs_cull / cs_cull_spans
// compute kernels on every GPU backend.
type CullSpanGPU struct {
	_                                            structs.HostLayout
	FirstItem, ItemCount, ChunkStart, ChunkCount uint32
	CullRect                                     [4]float32
}

// CullChunkGPU is the 16-byte compute-cull chunk descriptor (at most CullChunkSize items).
type CullChunkGPU struct {
	_                                         structs.HostLayout
	FirstItem, ItemCount, SpanIdx, CullDomain uint32
}

// CullSpanKind selects the pipeline that draws one GPU cull span.
type CullSpanKind uint8

const (
	// CullSpanUnified is drawn with the unified primitive pipeline.
	CullSpanUnified CullSpanKind = iota
	// CullSpanCustom is a run of consecutive KindCustom items sharing one material
	// and one texture binding, drawn as a single instanced custom-pipeline draw.
	CullSpanCustom
)

// CullSpanInfo is the CPU-side draw metadata for one GPU cull span.
type CullSpanInfo struct {
	Kind      CullSpanKind
	Backdrop  bool // custom run reads the backdrop (always a single item)
	MatID     uint16
	BindID    uint16
	SceneSpan uint32
}

// CullSpanPlan splits every GPUScene span into GPU cull spans at KindCustom
// boundaries so GPU compute culling stays enabled when custom shader items are
// present: the backend draws unified spans with the unified pipeline and custom
// spans with their material pipeline, each from its own indirect-args slot
// (2*i for Pass B, 2*i+1 for the Pass A opaque prefix), preserving painter's order.
// Build is allocation-free once the plan's slices reach steady-state capacity.
type CullSpanPlan struct {
	Spans  []CullSpanGPU
	Info   []CullSpanInfo
	Chunks []CullChunkGPU
	// SceneSpanFirst has one entry per scene span plus a terminator: the GPU spans
	// of scene span s are [SceneSpanFirst[s], SceneSpanFirst[s+1]). A scene without
	// spans is treated as one implicit span covering all items.
	SceneSpanFirst []uint32
	ItemSum        uint64
	CustomSpans    uint32
}

// Reset clears the plan while retaining slice capacities.
func (p *CullSpanPlan) Reset() {
	p.Spans, p.Info, p.Chunks, p.SceneSpanFirst = p.Spans[:0], p.Info[:0], p.Chunks[:0], p.SceneSpanFirst[:0]
	p.ItemSum, p.CustomSpans = 0, 0
}

// SpanRange returns the GPU span range [first, end) of scene span s.
func (p *CullSpanPlan) SpanRange(s int) (first, end int) {
	if s < 0 || s+1 >= len(p.SceneSpanFirst) {
		return 0, 0
	}
	return int(p.SceneSpanFirst[s]), int(p.SceneSpanFirst[s+1])
}

// CustomReadsBackdrop reports whether a KindCustom item bound to (matID, bindID)
// samples the rendered backdrop and therefore needs a per-item backdrop capture.
func CustomReadsBackdrop(sc *scene.GPUScene, mats *MaterialRegistry, matID, bindID uint16) bool {
	if sc != nil && int(bindID) > 0 && int(bindID) < len(sc.CustomBindings) && sc.CustomBindings[bindID].Flags&scene.CustomBindBackdrop != 0 {
		return true
	}
	if mats != nil && matID != 0 {
		if me, ok := mats.Get(matID); ok {
			return me.Desc.ReadsBackdrop
		}
	}
	return false
}

// Build fills p from sc using the per-scene-span cull specs (see BuildSpanCullSpecs).
func (p *CullSpanPlan) Build(sc *scene.GPUScene, specs []scene.SpanCullSpec, mats *MaterialRegistry) {
	p.Reset()
	if sc == nil {
		p.SceneSpanFirst = append(p.SceneSpanFirst, 0)
		return
	}
	nItems := uint32(len(sc.Items))
	noCustom := sc.SnapGen != 0 && sc.SceneFlags&scene.SceneFlagHasCustom == 0 && len(sc.CustomBindings) == 0
	var lastMat uint16
	var lastBackdrop bool
	addSpan := func(sceneSpan, first, count uint32, info CullSpanInfo, spec scene.SpanCullSpec) {
		c0 := uint32(len(p.Chunks))
		for off := uint32(0); off < count; off += CullChunkSize {
			p.Chunks = append(p.Chunks, CullChunkGPU{
				FirstItem:  first + off,
				ItemCount:  min(CullChunkSize, count-off),
				SpanIdx:    uint32(len(p.Spans)),
				CullDomain: uint32(spec.Domain),
			})
		}
		info.SceneSpan = sceneSpan
		p.Info = append(p.Info, info)
		p.Spans = append(p.Spans, CullSpanGPU{
			FirstItem: first, ItemCount: count, ChunkStart: c0, ChunkCount: uint32(len(p.Chunks)) - c0,
			CullRect: [4]float32{float32(spec.Rect.X), float32(spec.Rect.Y), float32(spec.Rect.W), float32(spec.Rect.H)},
		})
		if info.Kind == CullSpanCustom {
			p.CustomSpans++
		}
	}
	splitSpan := func(si, first, count uint32, spec scene.SpanCullSpec) {
		end := min(first+count, nItems)
		if end <= first {
			return
		}
		if noCustom {
			addSpan(si, first, end-first, CullSpanInfo{}, spec)
			return
		}
		runStart := first
		for i := first; i < end; {
			if k, _, _ := scene.UnpackItemKind(sc.Items[i].Kind); k != scene.KindCustom {
				i++
				continue
			}
			if i > runStart {
				addSpan(si, runStart, i-runStart, CullSpanInfo{}, spec)
			}
			matID, bindID := scene.ResolveCustomItem(sc, i)
			backdrop := lastBackdrop
			if matID != lastMat || matID == 0 {
				backdrop = CustomReadsBackdrop(sc, mats, matID, 0)
				lastMat, lastBackdrop = matID, backdrop
			}
			backdrop = backdrop || CustomReadsBackdrop(sc, nil, matID, bindID)
			j := i + 1
			for !backdrop && j < end {
				k, _, _ := scene.UnpackItemKind(sc.Items[j].Kind)
				if k != scene.KindCustom {
					break
				}
				if m, b := scene.ResolveCustomItem(sc, j); m != matID || b != bindID {
					break
				}
				j++
			}
			addSpan(si, i, j-i, CullSpanInfo{Kind: CullSpanCustom, Backdrop: backdrop, MatID: matID, BindID: bindID}, spec)
			i, runStart = j, j
		}
		if end > runStart {
			addSpan(si, runStart, end-runStart, CullSpanInfo{}, spec)
		}
	}
	if len(sc.Spans) == 0 {
		p.ItemSum = uint64(nItems)
		p.SceneSpanFirst = append(p.SceneSpanFirst, 0)
		var spec scene.SpanCullSpec
		if len(specs) > 0 {
			spec = specs[0]
		}
		splitSpan(0, 0, nItems, spec)
		p.SceneSpanFirst = append(p.SceneSpanFirst, uint32(len(p.Spans)))
		return
	}
	for i, sp := range sc.Spans {
		p.SceneSpanFirst = append(p.SceneSpanFirst, uint32(len(p.Spans)))
		var spec scene.SpanCullSpec
		if i < len(specs) {
			spec = specs[i]
		}
		p.ItemSum += uint64(sp.ItemCount)
		splitSpan(uint32(i), sp.FirstItem, sp.ItemCount, spec)
	}
	p.SceneSpanFirst = append(p.SceneSpanFirst, uint32(len(p.Spans)))
}

// CustomRunEnd returns the end of the run of visible draw-list entries starting at
// drawIndices[idx] (a KindCustom item) that share its material and binding and can be
// drawn as one instanced custom draw. Backdrop-reading items never batch.
func CustomRunEnd(sc *scene.GPUScene, mats *MaterialRegistry, drawIndices []uint32, idx, end int) int {
	if idx >= end {
		return end
	}
	first := drawIndices[idx] & 0xFFFFF
	if int(first) >= len(sc.Items) {
		return idx + 1
	}
	matID, bindID := scene.ResolveCustomItem(sc, first)
	if CustomReadsBackdrop(sc, mats, matID, bindID) {
		return idx + 1
	}
	j := idx + 1
	for ; j < end; j++ {
		it := drawIndices[j] & 0xFFFFF
		if int(it) >= len(sc.Items) {
			break
		}
		if k, _, _ := scene.UnpackItemKind(sc.Items[it].Kind); k != scene.KindCustom {
			break
		}
		if m, b := scene.ResolveCustomItem(sc, it); m != matID || b != bindID {
			break
		}
	}
	return j
}
