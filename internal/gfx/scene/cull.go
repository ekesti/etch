package scene

import (
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/capwarn"
)

// MaxDrawItemIndex is the maximum item slot representable in the 20-bit draw index
// (DrawIndices packs item index in bits 0..19 and glyph/instance index in bits 20..31).
const MaxDrawItemIndex uint32 = (1 << 20) - 1

// CullMode selects whether per-frame visibility culling runs on CPU or GPU compute.
type CullMode uint8

const (
	CullCPU CullMode = iota
	CullGPU
)

// CullDomain controls which spatial region a span's items are culled against.
type CullDomain uint8

const (
	// CullViewportDirty culls items against the main viewport and active dirty rects.
	CullViewportDirty CullDomain = iota
	// CullTargetROI culls items strictly against SpanCullSpec.Rect (ignoring main
	// viewport and main-FB dirty rects). Used for ExportOnly subtrees and cache-miss
	// static cached layers (and their nested descendants).
	CullTargetROI
	// CullNone disables spatial viewport/dirty culling for the span while retaining
	// empty-bounds, front-facing, axis-clip, and transparent-color culling.
	CullNone
)

// SpanCullSpec overrides the spatial cull domain and target ROI for one span.
type SpanCullSpec struct {
	Domain CullDomain
	Rect   geom.RectF
}

// CullThresholds calibrates the CPU vs GPU culling crossover.
type CullThresholds struct {
	PartialCPUMax, FullCPUMax, PanGPUMinItems int
}

// DefaultTBDRThresholds returns calibrated thresholds for Apple Silicon / TBDR GPUs.
func DefaultTBDRThresholds() CullThresholds { return CullThresholds{1000, 1000, 256} }

// DefaultIMRThresholds returns calibrated thresholds for desktop IMR GPUs (RADV/D3D12).
func DefaultIMRThresholds() CullThresholds { return CullThresholds{5000, 1000, 256} }

// SelectCullMode chooses CullCPU or CullGPU from scene size, visibility, dirty area, and pan state.
func SelectCullMode(totalItems, estVisible int, dirtyAreaFrac float32, hasActivePan bool, cfg CullThresholds) CullMode {
	if hasActivePan && totalItems >= cfg.PanGPUMinItems {
		return CullGPU
	}
	if dirtyAreaFrac < 0.99 && estVisible <= cfg.PartialCPUMax {
		return CullCPU
	}
	if dirtyAreaFrac >= 0.99 && (estVisible < cfg.FullCPUMax || totalItems < cfg.FullCPUMax) {
		return CullCPU
	}
	return CullGPU
}

// SpanDrawRange records the slice ranges emitted into CPUDrawList for one SpanDesc.
type SpanDrawRange struct {
	OpaqueStart, OpaqueCount uint32
	DrawStart, DrawCount     uint32
	BucketStart, BucketCount uint32
	ScreenBounds             geom.RectF
}

// CPUDrawList holds zero-alloc reusable CPU culling outputs for Pass A and Pass B.
type CPUDrawList struct {
	OpaqueIndices, DrawIndices []uint32
	Buckets                    []DrawBucket
	Spans                      []SpanDrawRange
}

// Reset clears all output slices while preserving backing capacities.
func (d *CPUDrawList) Reset() {
	d.OpaqueIndices, d.DrawIndices = d.OpaqueIndices[:0], d.DrawIndices[:0]
	d.Buckets, d.Spans = d.Buckets[:0], d.Spans[:0]
}

// CPUDrawListBuilder culls GPUScene items against viewport and dirty rectangles on CPU.
type CPUDrawListBuilder struct{}

// Build populates dst with per-span Pass A opaque indices, Pass B draw indices, and PSO buckets.
// Once dst slices have sufficient capacity, Build performs zero heap allocations.
func (b *CPUDrawListBuilder) Build(sc *GPUScene, dirtyRects []geom.RectF, viewport geom.RectF, dst *CPUDrawList) {
	b.BuildWithDomains(sc, dirtyRects, false, viewport, nil, dst)
}

// BuildWithDomains populates dst with per-span visibility culling, honoring per-span
// CullDomain/CullRect overrides (e.g. CullTargetROI for ExportOnly and cache-miss
// cached layers) and dirtyEmpty (culling all CullViewportDirty spans to 0 items while
// leaving CullTargetROI and CullNone spans intact). Zero allocations when dst is warm.
func (b *CPUDrawListBuilder) BuildWithDomains(sc *GPUScene, dirtyRects []geom.RectF, dirtyEmpty bool, viewport geom.RectF, spanCull []SpanCullSpec, dst *CPUDrawList) {
	if dst == nil {
		return
	}
	dst.Reset()
	if sc == nil || len(sc.Items) == 0 || len(sc.Bounds) == 0 {
		return
	}
	if len(spanCull) == 0 && (viewport.W <= 0 || viewport.H <= 0) {
		return
	}
	nItems := uint32(min(len(sc.Items), len(sc.Bounds)))
	if len(sc.Spans) == 0 {
		var spec SpanCullSpec
		if len(spanCull) > 0 {
			spec = spanCull[0]
		}
		b.cullSpan(sc, 0, nItems, dirtyRects, dirtyEmpty, viewport, spec, dst)
	} else {
		for i := range sc.Spans {
			sp := sc.Spans[i]
			var spec SpanCullSpec
			if i < len(spanCull) {
				spec = spanCull[i]
			}
			b.cullSpan(sc, min(sp.FirstItem, nItems), min(sp.FirstItem+sp.ItemCount, nItems), dirtyRects, dirtyEmpty, viewport, spec, dst)
		}
	}
}

func (b *CPUDrawListBuilder) cullSpan(sc *GPUScene, start, end uint32, dirtyRects []geom.RectF, dirtyEmpty bool, viewport geom.RectF, spec SpanCullSpec, dst *CPUDrawList) {
	opqStart, drawStart, bucketStart := uint32(len(dst.OpaqueIndices)), uint32(len(dst.DrawIndices)), uint32(len(dst.Buckets))
	var sb geom.RectF
	skipAll := (spec.Domain == CullViewportDirty && (dirtyEmpty || viewport.W <= 0 || viewport.H <= 0)) ||
		(spec.Domain == CullTargetROI && (spec.Rect.W <= 0 || spec.Rect.H <= 0))
	if skipAll {
		dst.Spans = append(dst.Spans, SpanDrawRange{
			OpaqueStart: opqStart, DrawStart: drawStart, BucketStart: bucketStart,
		})
		return
	}
	if end > MaxDrawItemIndex+1 {
		if start > MaxDrawItemIndex {
			capwarn.Add(capwarn.DrawItems, uint64(end-start))
			dst.Spans = append(dst.Spans, SpanDrawRange{
				OpaqueStart: opqStart, DrawStart: drawStart, BucketStart: bucketStart,
			})
			return
		}
		capwarn.Add(capwarn.DrawItems, uint64(end-(MaxDrawItemIndex+1)))
		end = MaxDrawItemIndex + 1
	}
	for i := start; i < end; i++ {
		cb := sc.Bounds[i]
		if cb.LX1 <= cb.LX0 || cb.LY1 <= cb.LY0 {
			continue
		}
		xfIdx, flags := UnpackXFFlags(cb.XFFlags)
		if int(xfIdx) >= len(sc.Transforms) || sc.Transforms[xfIdx].FrontFacing == 0 {
			continue
		}
		sr, ok := ProjectRectH(sc.Transforms[xfIdx], geom.RectF{X: float64(cb.LX0), Y: float64(cb.LY0), W: float64(cb.LX1 - cb.LX0), H: float64(cb.LY1 - cb.LY0)})
		if !ok {
			continue
		}
		it := sc.Items[i]
		if isParamColorTransparent(sc, it, flags) {
			continue
		}
		isAxisRectClip := false
		if it.ClipIdx >= 0 && int(it.ClipIdx) < len(sc.Clips) && sc.Transforms[xfIdx].IsAxisAligned != 0 && sc.Transforms[xfIdx].IsPersp == 0 {
			if cn := sc.Clips[it.ClipIdx]; cn.Flags&uint32(ClipFlagAxisRect) != 0 && cn.ParentIdx < 0 {
				isAxisRectClip = true
				cx0, cy0 := max(sr.X, float64(cn.Rect[0])), max(sr.Y, float64(cn.Rect[1]))
				cx1, cy1 := min(sr.X+sr.W, float64(cn.Rect[0]+cn.Rect[2])), min(sr.Y+sr.H, float64(cn.Rect[1]+cn.Rect[3]))
				if cx1 <= cx0 || cy1 <= cy0 {
					continue
				}
				sr = geom.RectF{X: cx0, Y: cy0, W: cx1 - cx0, H: cy1 - cy0}
			}
		}
		switch spec.Domain {
		case CullNone:
		case CullTargetROI:
			if !rectIntersects(sr, spec.Rect) {
				continue
			}
		default:
			if !rectIntersects(sr, viewport) {
				continue
			}
			hit := len(dirtyRects) == 0
			for d := range dirtyRects {
				if rectIntersects(sr, dirtyRects[d]) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		if sb.W == 0 {
			sb = sr
		} else {
			x0, y0 := min(sb.X, sr.X), min(sb.Y, sr.Y)
			sb = geom.RectF{X: x0, Y: y0, W: max(sb.X+sb.W, sr.X+sr.W) - x0, H: max(sb.Y+sb.H, sr.Y+sr.H) - y0}
		}
		if flags&FlagOpaqueRect != 0 && it.Param[0] == 0 && (it.ClipIdx == ClipNone || isAxisRectClip) {
			if k, pid, _ := UnpackItemKind(it.Kind); k == KindRect {
				paramOK := flags&FlagParamColor == 0 || (int(pid) < len(sc.Params) && sc.Params[pid].Color[3] >= 0.999)
				if paramOK {
					dst.OpaqueIndices = append(dst.OpaqueIndices, i)
				}
			}
		}
		drawFirst, instCount := uint32(len(dst.DrawIndices)), max(cb.GlyphCount, 1)
		for g := uint32(0); g < instCount; g++ {
			dst.DrawIndices = append(dst.DrawIndices, i|(g<<20))
		}
		if nb := len(dst.Buckets); nb > int(bucketStart) && dst.Buckets[nb-1].PSOBucket == cb.PSOBucket {
			dst.Buckets[nb-1].Count += instCount
		} else {
			dst.Buckets = append(dst.Buckets, DrawBucket{PSOBucket: cb.PSOBucket, FirstIdx: drawFirst, Count: instCount})
		}
	}
	dst.Spans = append(dst.Spans, SpanDrawRange{
		OpaqueStart: opqStart, OpaqueCount: uint32(len(dst.OpaqueIndices)) - opqStart,
		DrawStart: drawStart, DrawCount: uint32(len(dst.DrawIndices)) - drawStart,
		BucketStart: bucketStart, BucketCount: uint32(len(dst.Buckets)) - bucketStart,
		ScreenBounds: sb,
	})
}

func isParamColorTransparent(sc *GPUScene, it Item, flags ItemFlags) bool {
	if flags&FlagParamColor == 0 {
		return false
	}
	k, pid, _ := UnpackItemKind(it.Kind)
	if k == KindBackdrop || k == KindImage || k == KindGradient || k == KindCustom || (k == KindRect && it.Param[0] > 0) || pid == 0 || int(pid) >= len(sc.Params) {
		return false
	}
	c := sc.Params[pid].Color
	return c[3] <= 0 && c[0] == 0 && c[1] == 0 && c[2] == 0
}

func rectIntersects(a, b geom.RectF) bool {
	return a.W > 0 && a.H > 0 && b.W > 0 && b.H > 0 &&
		a.X < b.X+b.W && a.X+a.W > b.X && a.Y < b.Y+b.H && a.Y+a.H > b.Y
}
