package gpu

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/scene"
)

// RDGLoweringMode selects the hardware render-dependency-graph lowering path.
type RDGLoweringMode uint8

const (
	RDGLowerTBDRMemoryless RDGLoweringMode = iota
	RDGLowerIMRL2Scratch
)

// RDGPassKind identifies a logical pass inside a compiled RDGPlan.
type RDGPassKind uint8

const (
	RDGPassGPUCull RDGPassKind = iota
	RDGPassMainRender
	RDGPassLayerPush
	RDGPassLayerPop
	RDGPassScratchGroup
	RDGPassComputeROIBlur
	RDGPassExport
)

// RDGTargetFormat selects the pixel/depth storage format for an RDG target.
type RDGTargetFormat uint8

const (
	RDGFormatBGRA8Unorm RDGTargetFormat = iota
	RDGFormatRGBA8Unorm
	RDGFormatDepth32F
)

// RDGTargetStorage classifies the canonical backing storage of an RDG target.
type RDGTargetStorage uint8

const (
	RDGStorageTBDRMemoryless RDGTargetStorage = iota
	RDGStorageScratchAtlas
	RDGStoragePerGroup
	RDGStorageCache
	RDGStorageBlurOutput
	RDGStorageExport
)

// RDGTargetDesc describes a pointer-free RDG transient, compute, cached, or export target.
type RDGTargetDesc struct {
	ID, ExportID                       uint16
	Memoryless, Persistent, Exportable bool
	HasDraws                           bool
	Storage                            RDGTargetStorage
	Format                             RDGTargetFormat
	CacheFlags                         uint8
	Width, Height                      uint32
	ParentTargetIdx                    int32
	CacheKey                           uint64
	CacheGen                           uint64
	TempSlotRect                       geom.RectF
	ROI                                geom.RectF
	ParentROI                          geom.RectF
}

// CacheDimsMatch reports whether a cached layer texture of size (cachedW, cachedH)
// can satisfy a target request of size (wantW, wantH). In CacheScaled mode, dimensions
// within [0.5x, 2.0x] of the cached texture reuse the bitmap with bilinear resampling.
func CacheDimsMatch(cachedW, cachedH, wantW, wantH int, scaled bool) bool {
	if cachedW <= 0 || cachedH <= 0 || wantW <= 0 || wantH <= 0 {
		return false
	}
	if !scaled {
		return cachedW == wantW && cachedH == wantH
	}
	return wantW*2 >= cachedW && wantW <= cachedW*2 && wantH*2 >= cachedH && wantH <= cachedH*2
}

// IsDescendantOfHitCache reports whether tgtIdx or any enclosing ancestor target
// is already satisfied by a static layer cache hit this frame.
func IsDescendantOfHitCache(targets []RDGTargetDesc, hits []bool, tgtIdx int32) bool {
	for cur := tgtIdx; cur >= 0 && int(cur) < len(targets); cur = targets[cur].ParentTargetIdx {
		if int(cur) < len(hits) && hits[cur] {
			return true
		}
	}
	return false
}

// RDGPass describes a pointer-free compiled pass in execution order.
type RDGPass struct {
	Kind                                                                 RDGPassKind
	Blend                                                                scene.BlendMode
	Mask                                                                 scene.MaskMode
	CullDomain                                                           scene.CullDomain
	SampleNearest, UseScissoredPerGroup, UseLocalRead, EmitExportBarrier bool
	EffectPad                                                            uint16
	SpanStart, SpanCount                                                 uint32
	LayerOpIdx, TargetIdx, SecondaryTargetIdx, DstTargetIdx              int32
	BlurRadius                                                           float32
	ProgDir                                                              [2]float32
	ProgStartFrac                                                        float32
	CopyROI, LayerBounds, AtlasSlotRect, MaskSlotRect, CullRect          geom.RectF
}

// BuildSpanCullSpecs fills dst with one scene.SpanCullSpec per GPUScene span from plan.
// Spans inside a cache-hit target subtree receive an empty CullTargetROI so CPU and GPU
// culling skip them cleanly; ExportOnly and cache-miss cached subtrees receive CullTargetROI
// with their target ROI so off-viewport and off-dirty items survive culling.
// Reuses dst in place for zero steady-state allocations.
func BuildSpanCullSpecs(plan *RDGPlan, numSpans int, cacheHits []bool, dst []scene.SpanCullSpec) []scene.SpanCullSpec {
	if numSpans <= 0 {
		return dst[:0]
	}
	if cap(dst) < numSpans {
		dst = make([]scene.SpanCullSpec, numSpans)
	} else {
		dst = dst[:numSpans]
		clear(dst)
	}
	if plan == nil {
		return dst
	}
	for i := range plan.Passes {
		p := &plan.Passes[i]
		if p.SpanCount == 0 || (p.Kind != RDGPassMainRender && p.Kind != RDGPassExport) {
			continue
		}
		if p.DstTargetIdx >= 0 && IsDescendantOfHitCache(plan.Targets, cacheHits, p.DstTargetIdx) {
			end := min(int(p.SpanStart+p.SpanCount), numSpans)
			for s := int(p.SpanStart); s < end; s++ {
				dst[s] = scene.SpanCullSpec{Domain: scene.CullTargetROI}
			}
			continue
		}
		if p.CullDomain == scene.CullViewportDirty {
			continue
		}
		spec := scene.SpanCullSpec{Domain: p.CullDomain, Rect: p.CullRect}
		end := min(int(p.SpanStart+p.SpanCount), numSpans)
		for s := int(p.SpanStart); s < end; s++ {
			dst[s] = spec
		}
	}
	return dst
}

func rectOverlapsAny(rc geom.RectF, rects []geom.RectF) bool {
	if rc.W <= 0 || rc.H <= 0 {
		return false
	}
	for _, d := range rects {
		if rc.X < d.X+d.W && rc.X+rc.W > d.X && rc.Y < d.Y+d.H && rc.Y+rc.H > d.Y {
			return true
		}
	}
	return false
}

// MarkPartialDirtySkippedTargets marks offscreen targets in dst that are
// disjoint from activeDirty (and propagates skipped status to all descendants
// in ascending target order) before pass execution so nested child layers and
// blurs never half-bake a skipped parent or static cached layer.
// Existing true entries in dst (e.g. zero-alpha/zero-size pre-skips) are
// preserved and propagated to descendants.
func MarkPartialDirtySkippedTargets(plan *RDGPlan, activeDirty []geom.RectF, dst []bool) {
	if plan == nil || len(activeDirty) == 0 {
		return
	}
	n := min(len(plan.Targets), len(dst))
	for t := range n {
		td := &plan.Targets[t]
		if td.Memoryless || td.ExportID != 0 {
			continue
		}
		if dst[t] {
			continue
		}
		if td.ParentTargetIdx >= 0 && int(td.ParentTargetIdx) < n {
			if dst[td.ParentTargetIdx] {
				dst[t] = true
			}
			continue
		}
		roi := td.ROI
		if (roi.W <= 0 || roi.H <= 0) && td.Storage != RDGStorageScratchAtlas {
			roi = td.TempSlotRect
		}
		if !rectOverlapsAny(roi, activeDirty) {
			dst[t] = true
		}
	}
}

// RDGPlan holds the compiled hardware-lowered target descriptors and pass sequence.
type RDGPlan struct {
	Mode                   RDGLoweringMode
	CullMode               scene.CullMode
	MainNeedsDepthPreserve bool
	Targets                []RDGTargetDesc
	Passes                 []RDGPass
	ScratchBytesUsed       uint32
	CacheLayerRejects      uint32
}

// Reset clears the plan while retaining slice capacities for 0-alloc reuse.
func (p *RDGPlan) Reset() {
	p.Mode, p.CullMode, p.MainNeedsDepthPreserve, p.ScratchBytesUsed, p.CacheLayerRejects = 0, 0, false, 0, 0
	p.Targets, p.Passes = p.Targets[:0], p.Passes[:0]
}

// CacheLayerMaxDim returns the maximum pixel dimension permitted for CacheLayer
// targets under caps, falling back to DefaultMaxCacheLayerSize when Caps.MaxTextureSize == 0.
func CacheLayerMaxDim(caps Caps) uint32 {
	if caps.MaxTextureSize <= 0 {
		return DefaultMaxCacheLayerSize
	}
	return uint32(caps.MaxTextureSize)
}

type rdgLayerFrame struct {
	opIdx, tgtIdx, maskTgtIdx                     int32
	op                                            scene.LayerOp
	maskMode                                      scene.MaskMode
	spanStart                                     uint32
	memless, useLocal, scissored, inCachedSubtree bool
	roi, slotRect, maskRect                       geom.RectF
}

// RDGCompiler lowers a GPUScene into a backend-adapted RDGPlan with 0 allocs warm.
type RDGCompiler struct {
	stack                []rdgLayerFrame
	tmpPasses            []RDGPass
	pairStack            []int
	opPaired             []bool
	opHasMask            []bool
	opElided             []bool
	opHasCustom          []bool
	spanHasCustom        []bool
	atlasX, atlasY, rowH uint32
}

// isNoOpLayerPush reports whether a paired LayerOpPush has no compositing effect
// (opacity == 1, normal blend, no mask/blur/pad/color-filter) and can be elided
// when it has no direct child LayerOpMaskBegin.
func isNoOpLayerPush(op scene.LayerOp) bool {
	return op.Kind == scene.LayerOpPush &&
		op.CacheKey == 0 &&
		op.Opacity >= 1.0-1e-4 &&
		op.Blend == scene.BlendNormal &&
		op.Mask == scene.MaskNone &&
		op.BlurRadius <= 0 &&
		op.EffectPad == 0 &&
		op.ColorFilter[3] == 0
}

// Compile lowers sc into dst for caps, cullMode, and viewport.
func (c *RDGCompiler) Compile(sc *scene.GPUScene, caps Caps, cullMode scene.CullMode, viewport geom.RectF, dst *RDGPlan) {
	if dst == nil {
		return
	}
	dst.Reset()
	dst.CullMode, dst.Mode = cullMode, RDGLowerIMRL2Scratch
	if ((caps.Backend == BackendMetal && caps.UnifiedMemory) || caps.HasLazilyAllocated) && caps.MaxMemorylessDepth > 0 {
		dst.Mode = RDGLowerTBDRMemoryless
	}
	if sc == nil {
		return
	}
	allowLocalRead := dst.Mode == RDGLowerTBDRMemoryless && caps.Backend == BackendVulkan && caps.HasLazilyAllocated
	scratchBudget := max(caps.IMRScratchBudgetBytes, DefaultIMRScratchBudgetBytes)
	maxCacheDim := CacheLayerMaxDim(caps)
	vp, scale := viewport, sc.Scale
	if vp.W <= 0 || vp.H <= 0 {
		vp = geom.RectF{W: float64(sc.LayoutWidth), H: float64(sc.LayoutHeight)}
	}
	if scale <= 0 {
		scale = 1
	}
	c.stack, c.atlasX, c.atlasY, c.rowH = c.stack[:0], 0, 0, 0
	c.pairStack = c.pairStack[:0]
	nOps := len(sc.LayerOps)
	if cap(c.opPaired) < nOps {
		c.opPaired = make([]bool, nOps)
	} else {
		c.opPaired = c.opPaired[:nOps]
		clear(c.opPaired)
	}
	if cap(c.opHasMask) < nOps {
		c.opHasMask = make([]bool, nOps)
	} else {
		c.opHasMask = c.opHasMask[:nOps]
		clear(c.opHasMask)
	}
	if cap(c.opElided) < nOps {
		c.opElided = make([]bool, nOps)
	} else {
		c.opElided = c.opElided[:nOps]
		clear(c.opElided)
	}
	if cap(c.opHasCustom) < nOps {
		c.opHasCustom = make([]bool, nOps)
	} else {
		c.opHasCustom = c.opHasCustom[:nOps]
		clear(c.opHasCustom)
	}
	numSpans := uint32(len(sc.Spans))
	scanCustom := dst.Mode == RDGLowerTBDRMemoryless && nOps > 0 && numSpans > 0 &&
		(sc.SceneFlags&scene.SceneFlagHasCustom != 0 || sc.SnapGen == 0 || len(sc.CustomBindings) > 0)
	if scanCustom {
		if cap(c.spanHasCustom) < int(numSpans) {
			c.spanHasCustom = make([]bool, numSpans)
		} else {
			c.spanHasCustom = c.spanHasCustom[:numSpans]
			clear(c.spanHasCustom)
		}
		anyCustom := false
		for sIdx, sp := range sc.Spans {
			end := min(int(sp.FirstItem+sp.ItemCount), len(sc.Items))
			for it := int(sp.FirstItem); it < end; it++ {
				if kind, _, _ := scene.UnpackItemKind(sc.Items[it].Kind); kind == scene.KindCustom {
					c.spanHasCustom[sIdx] = true
					anyCustom = true
					break
				}
			}
		}
		scanCustom = anyCustom
	}
	scanSpan := uint32(0)
	for i, op := range sc.LayerOps {
		if scanCustom {
			if ts := min(op.SpanIdx, numSpans); ts > scanSpan {
				if len(c.pairStack) > 0 {
					top := c.pairStack[len(c.pairStack)-1]
					if !c.opHasCustom[top] {
						for s := scanSpan; s < ts; s++ {
							if c.spanHasCustom[s] {
								c.opHasCustom[top] = true
								break
							}
						}
					}
				}
				scanSpan = ts
			}
		}
		switch op.Kind {
		case scene.LayerOpPush, scene.LayerOpMaskBegin, scene.LayerOpEffect:
			if op.Kind == scene.LayerOpEffect && op.Flags&scene.LayerOpFlagStandalone != 0 {
				continue
			}
			if op.Kind == scene.LayerOpMaskBegin && len(c.pairStack) > 0 {
				c.opHasMask[c.pairStack[len(c.pairStack)-1]] = true
			}
			c.pairStack = append(c.pairStack, i)
		case scene.LayerOpMaskEnd:
			if n := len(c.pairStack); n > 0 {
				pushIdx := c.pairStack[n-1]
				if sc.LayerOps[pushIdx].Kind == scene.LayerOpMaskBegin {
					c.pairStack = c.pairStack[:n-1]
					c.opPaired[pushIdx] = true
					// Propagate KindCustom upward from mask to enclosing LayerOpPush (MT-04):
					// a non-memoryless mask target must not leave its parent layer memoryless.
					if c.opHasCustom[pushIdx] && len(c.pairStack) > 0 {
						c.opHasCustom[c.pairStack[len(c.pairStack)-1]] = true
					}
				}
			}
		case scene.LayerOpPop:
			if n := len(c.pairStack); n > 0 {
				pushIdx := c.pairStack[n-1]
				pushKind := sc.LayerOps[pushIdx].Kind
				if pushKind == scene.LayerOpPush || pushKind == scene.LayerOpEffect {
					c.pairStack = c.pairStack[:n-1]
					c.opPaired[pushIdx] = true
					if isNoOpLayerPush(sc.LayerOps[pushIdx]) && !c.opHasMask[pushIdx] {
						c.opElided[pushIdx] = true
						c.opElided[i] = true
					}
					// Propagate KindCustom upward to enclosing layers (covers both elided
					// no-op pushes and nested offscreen custom sub-layers on TBDR).
					if c.opHasCustom[pushIdx] && len(c.pairStack) > 0 {
						c.opHasCustom[c.pairStack[len(c.pairStack)-1]] = true
					}
				}
			}
		case scene.LayerOpExport:
			if scanCustom && op.ExportOnly && op.SpanIdx < numSpans {
				spCnt := op.SpanCount
				if spCnt == 0 {
					spCnt = 1
				}
				if op.SpanIdx+spCnt > numSpans {
					spCnt = numSpans - op.SpanIdx
				}
				if i+1 < len(sc.LayerOps) && sc.LayerOps[i+1].SpanIdx > op.SpanIdx && op.SpanIdx+spCnt > sc.LayerOps[i+1].SpanIdx {
					spCnt = sc.LayerOps[i+1].SpanIdx - op.SpanIdx
				}
				scanSpan = max(scanSpan, op.SpanIdx+spCnt)
			}
		}
	}
	// No scatter pass: per the GPUScene pool upload contract the CPU pools are the
	// single PatchRec authority and backends upload patched slots directly.
	if cullMode == scene.CullGPU {
		dst.Passes = append(dst.Passes, RDGPass{Kind: RDGPassGPUCull, LayerOpIdx: -1, TargetIdx: -1, SecondaryTargetIdx: -1, DstTargetIdx: -1})
	}
	curSpan := uint32(0)
	for opIdx, op := range sc.LayerOps {
		if c.opElided[opIdx] {
			continue
		}
		if targetSpan := min(op.SpanIdx, numSpans); targetSpan > curSpan {
			curTgt, curOpIdx, curLocal, curScissored, curROI := int32(-1), int32(-1), false, false, geom.RectF{}
			cullDomain, cullRect := scene.CullViewportDirty, geom.RectF{}
			if n := len(c.stack); n > 0 {
				top := &c.stack[n-1]
				curTgt, curOpIdx, curLocal, curScissored, curROI = top.tgtIdx, top.opIdx, top.useLocal, top.scissored, top.roi
				if top.inCachedSubtree {
					cullDomain, cullRect = scene.CullTargetROI, top.roi
				}
			}
			if curTgt >= 0 && int(curTgt) < len(dst.Targets) {
				dst.Targets[curTgt].HasDraws = true
			}
			dst.Passes = append(dst.Passes, RDGPass{Kind: RDGPassMainRender, CullDomain: cullDomain, SpanStart: curSpan, SpanCount: targetSpan - curSpan, LayerOpIdx: curOpIdx, TargetIdx: curTgt, SecondaryTargetIdx: -1, DstTargetIdx: curTgt, UseScissoredPerGroup: curScissored, UseLocalRead: curLocal, CopyROI: curROI, CullRect: cullRect})
			curSpan = targetSpan
		}
		pairedEffect := op.Kind == scene.LayerOpEffect && op.Flags&scene.LayerOpFlagStandalone == 0 && c.opPaired[opIdx]
		switch {
		case op.Kind == scene.LayerOpPush || op.Kind == scene.LayerOpMaskBegin || pairedEffect:
			hasBlur := (pairedEffect && (op.BlurRadius > 0 || op.EffectPad > 0)) || op.BlurRadius > 0
			cacheKey := uint64(0)
			if op.Kind == scene.LayerOpPush && op.CacheKey != 0 && op.CacheFlags&scene.LayerCacheBypass == 0 {
				cacheKey = op.CacheKey
			}
			pad := op.EffectPad
			if op.BlurRadius > 0 {
				pad = max(pad, uint16(math.Ceil(float64(op.BlurRadius)*3)))
			}
			var roi geom.RectF
			var w, h uint32
			if cacheKey != 0 {
				padded := padRectIf(true, op.Bounds, pad)
				if padded.W <= 0 || padded.H <= 0 || (vp.W > 0 && vp.H > 0 && (padded.X+padded.W <= vp.X || padded.X >= vp.X+vp.W || padded.Y+padded.H <= vp.Y || padded.Y >= vp.Y+vp.H)) {
					roi, w, h = geom.RectF{}, 0, 0
				} else {
					s := float64(scale)
					cw := max(uint32(math.Ceil(padded.W*s-1e-5)), 1)
					ch := max(uint32(math.Ceil(padded.H*s-1e-5)), 1)
					if cw > maxCacheDim || ch > maxCacheDim {
						cacheKey = 0
						dst.CacheLayerRejects++
						WarnCacheLayerOversize(cw, ch, maxCacheDim)
					} else {
						w, h = cw, ch
						roi = geom.RectF{X: padded.X, Y: padded.Y, W: float64(w) / s, H: float64(h) / s}
					}
				}
			}
			parentMemless := len(c.stack) == 0 || c.stack[len(c.stack)-1].memless
			hasCachedAncestor := false
			var cachedAncestorROI geom.RectF
			for k := len(c.stack) - 1; k >= 0; k-- {
				if tIdx := c.stack[k].tgtIdx; tIdx >= 0 && int(tIdx) < len(dst.Targets) && dst.Targets[tIdx].CacheKey != 0 {
					hasCachedAncestor = true
					cachedAncestorROI = c.stack[k].roi
					break
				}
			}
			// Memoryless TBDR attachments only live inside the main framebuffer render pass:
			// a child layer inside any non-memoryless offscreen RT (cached, blurred, or overflow)
			// must render offscreen and composite into its parent RT rather than mainFB.
			memless := parentMemless && cacheKey == 0 && dst.Mode == RDGLowerTBDRMemoryless && len(c.stack)+1 <= int(caps.MaxMemorylessDepth) && op.EffectPad == 0 && !hasBlur && !c.opHasCustom[opIdx]
			parentTgt := int32(-1)
			var parentROI geom.RectF
			if n := len(c.stack); n > 0 {
				parentTgt = c.stack[n-1].tgtIdx
				parentROI = c.stack[n-1].roi
			}
			if op.Kind == scene.LayerOpMaskBegin && !memless && parentTgt >= 0 && int(parentTgt) < len(dst.Targets) {
				// Align non-memoryless mask target 1:1 with its enclosing parent layer so
				// GPU mask UV sampling matches pixel-for-pixel without stretching (GFX-08).
				pt := dst.Targets[parentTgt]
				roi, w, h = parentROI, pt.Width, pt.Height
			} else if cacheKey == 0 {
				if hasCachedAncestor {
					if cachedAncestorROI.W <= 0 || cachedAncestorROI.H <= 0 {
						roi, w, h = geom.RectF{}, 0, 0
					} else {
						roi, w, h = clampAndPixels(padRectIf(!memless, op.Bounds, pad), cachedAncestorROI, scale)
					}
				} else {
					roi, w, h = clampAndPixels(padRectIf(!memless, op.Bounds, pad), vp, scale)
				}
			}
			frame := rdgLayerFrame{opIdx: int32(opIdx), op: op, tgtIdx: int32(len(dst.Targets)), maskTgtIdx: -1, spanStart: curSpan, memless: memless, useLocal: memless && allowLocalRead, inCachedSubtree: cacheKey != 0 || hasCachedAncestor, roi: roi, slotRect: roi}
			storage := RDGStorageTBDRMemoryless
			if cacheKey != 0 {
				frame.scissored = true
				storage = RDGStorageCache
			} else if !memless {
				// Nested offscreen ScratchRT layers MUST isolate via per-group RT to prevent ScratchRT read/write feedback loops.
				nestedIMR := parentTgt >= 0 && !dst.Targets[parentTgt].Memoryless
				fitAtlas := !nestedIMR && w <= 2048 && h <= 2048
				if fitAtlas {
					nextX, nextY, nextRowH := c.atlasX, c.atlasY, c.rowH
					if nextX > 0 && nextX+w > 2048 {
						nextX, nextY, nextRowH = 0, nextY+nextRowH, 0
					}
					if nextY+h > 2048 {
						fitAtlas = false
					} else if bytes := uint64(w) * uint64(h) * 4; uint64(dst.ScratchBytesUsed)+bytes <= uint64(scratchBudget) {
						dst.ScratchBytesUsed += uint32(bytes)
						frame.slotRect = geom.RectF{X: float64(nextX), Y: float64(nextY), W: float64(w), H: float64(h)}
						c.atlasX, c.atlasY, c.rowH = nextX+w, nextY, max(nextRowH, h)
					} else {
						fitAtlas = false
					}
				}
				if !fitAtlas {
					frame.scissored = true
					storage = RDGStoragePerGroup
				} else {
					storage = RDGStorageScratchAtlas
				}
			}
			dst.Targets = append(dst.Targets, RDGTargetDesc{
				ID: uint16(frame.tgtIdx + 1), Width: w, Height: h, Format: RDGFormatBGRA8Unorm,
				Storage: storage, Memoryless: memless, Persistent: cacheKey != 0, ParentTargetIdx: parentTgt,
				CacheKey: cacheKey, CacheGen: op.CacheGen, CacheFlags: op.CacheFlags,
				TempSlotRect: frame.slotRect, ROI: frame.roi, ParentROI: parentROI,
			})
			c.stack = append(c.stack, frame)
			if memless {
				dst.Passes = append(dst.Passes, RDGPass{Kind: RDGPassLayerPush, Blend: op.Blend, Mask: op.Mask, UseLocalRead: frame.useLocal, SpanStart: curSpan, LayerOpIdx: frame.opIdx, TargetIdx: frame.tgtIdx, SecondaryTargetIdx: -1, DstTargetIdx: frame.tgtIdx, CopyROI: frame.roi})
			}
		case op.Kind == scene.LayerOpPop || op.Kind == scene.LayerOpMaskEnd:
			if len(c.stack) == 0 {
				continue
			}
			topKind := c.stack[len(c.stack)-1].op.Kind
			if op.Kind == scene.LayerOpMaskEnd && topKind != scene.LayerOpMaskBegin {
				continue
			}
			if op.Kind == scene.LayerOpPop && topKind != scene.LayerOpPush && topKind != scene.LayerOpEffect {
				continue
			}
			f := c.stack[len(c.stack)-1]
			c.stack = c.stack[:len(c.stack)-1]
			parentTgt := int32(-1)
			var parentROI geom.RectF
			if n := len(c.stack); n > 0 {
				parentTgt = c.stack[n-1].tgtIdx
				parentROI = c.stack[n-1].roi
			}
			if op.Kind == scene.LayerOpMaskEnd && len(c.stack) > 0 {
				p := &c.stack[len(c.stack)-1]
				p.maskTgtIdx, p.maskMode, p.maskRect = f.tgtIdx, f.op.Mask, f.slotRect
			}
			srcTgt, effectPad := f.tgtIdx, f.op.EffectPad
			blurR := f.op.BlurRadius
			if blurR <= 0 && f.op.Kind == scene.LayerOpEffect && f.op.EffectPad > 0 {
				blurR = float32(f.op.EffectPad)
			}
			if blurR > 0 && op.Kind == scene.LayerOpPop && f.tgtIdx >= 0 && int(f.tgtIdx) < len(dst.Targets) {
				srcDesc := dst.Targets[f.tgtIdx]
				blurTgtIdx := int32(len(dst.Targets))
				dst.Targets = append(dst.Targets, RDGTargetDesc{
					ID: uint16(blurTgtIdx + 1), Width: srcDesc.Width, Height: srcDesc.Height,
					Storage: RDGStorageBlurOutput, Format: RDGFormatRGBA8Unorm,
					HasDraws:        srcDesc.HasDraws || srcDesc.Storage == RDGStorageCache,
					ParentTargetIdx: parentTgt, TempSlotRect: f.roi, ROI: f.roi, ParentROI: parentROI,
				})
				dst.Passes = append(dst.Passes, RDGPass{
					Kind: RDGPassComputeROIBlur, EffectPad: effectPad, SpanStart: curSpan,
					LayerOpIdx: f.opIdx, TargetIdx: blurTgtIdx, SecondaryTargetIdx: f.tgtIdx, DstTargetIdx: blurTgtIdx,
					BlurRadius: blurR, ProgDir: f.op.ProgDir, ProgStartFrac: f.op.ProgStartFrac,
					CopyROI: f.roi, LayerBounds: f.op.Bounds, AtlasSlotRect: f.slotRect,
				})
				srcTgt = blurTgtIdx
				effectPad = 0
			}
			if op.Kind == scene.LayerOpPop && parentTgt >= 0 && int(parentTgt) < len(dst.Targets) && srcTgt >= 0 && int(srcTgt) < len(dst.Targets) {
				st := &dst.Targets[srcTgt]
				if st.HasDraws || st.Storage == RDGStorageCache {
					dst.Targets[parentTgt].HasDraws = true
				}
			}
			isCachedTgt := srcTgt >= 0 && int(srcTgt) < len(dst.Targets) && dst.Targets[srcTgt].CacheKey != 0
			pass := RDGPass{
				Kind: RDGPassScratchGroup, Blend: f.op.Blend, Mask: f.op.Mask, EffectPad: effectPad, SampleNearest: !f.memless && !isCachedTgt, UseScissoredPerGroup: f.scissored, UseLocalRead: f.useLocal,
				SpanStart: f.spanStart, SpanCount: curSpan - f.spanStart, LayerOpIdx: f.opIdx, TargetIdx: srcTgt, SecondaryTargetIdx: f.maskTgtIdx, DstTargetIdx: parentTgt,
				CopyROI: f.roi, AtlasSlotRect: f.slotRect, MaskSlotRect: f.maskRect,
			}
			if f.memless {
				pass.Kind = RDGPassLayerPop
			}
			if f.op.Kind == scene.LayerOpMaskBegin {
				pass.SecondaryTargetIdx, pass.MaskSlotRect = f.tgtIdx, f.slotRect
			}
			if f.maskMode != 0 {
				pass.Mask = f.maskMode
			}
			dst.Passes = append(dst.Passes, pass)
		case op.Kind == scene.LayerOpBackdrop || op.Kind == scene.LayerOpEffect || op.Kind == scene.LayerOpExport:
			isExport := op.Kind == scene.LayerOpExport
			curTgt := int32(-1)
			var parentROI geom.RectF
			if n := len(c.stack); n > 0 {
				curTgt = c.stack[n-1].tgtIdx
				parentROI = c.stack[n-1].roi
			}
			hasCachedAncestor := false
			var cachedAncestorROI geom.RectF
			for k := len(c.stack) - 1; k >= 0; k-- {
				if tIdx := c.stack[k].tgtIdx; tIdx >= 0 && int(tIdx) < len(dst.Targets) && dst.Targets[tIdx].CacheKey != 0 {
					hasCachedAncestor = true
					cachedAncestorROI = c.stack[k].roi
					break
				}
			}
			roi, w, h := op.Bounds, uint32(0), uint32(0)
			effPad := op.EffectPad
			if isExport && op.ExportOnly && roi.W > 0 && roi.H > 0 {
				w, h = max(uint32(math.Ceil(roi.W*float64(scale))), 1), max(uint32(math.Ceil(roi.H*float64(scale))), 1)
			} else {
				if !isExport && effPad == 0 && op.BlurRadius > 0 {
					effPad = uint16(math.Ceil(float64(op.BlurRadius) * 3))
				}
				clampBounds := vp
				if !isExport && hasCachedAncestor {
					clampBounds = cachedAncestorROI
				}
				if !isExport && hasCachedAncestor && (cachedAncestorROI.W <= 0 || cachedAncestorROI.H <= 0) {
					roi, w, h = geom.RectF{}, 0, 0
				} else {
					roi, w, h = clampAndPixels(padRectIf(!isExport, op.Bounds, effPad), clampBounds, scale)
				}
			}
			tgtIdx := int32(len(dst.Targets))
			srcHasDraws := true
			if !isExport && curTgt >= 0 && int(curTgt) < len(dst.Targets) {
				pt := &dst.Targets[curTgt]
				srcHasDraws = pt.HasDraws || pt.Storage == RDGStorageCache || pt.Storage == RDGStorageTBDRMemoryless
			}
			tgt := RDGTargetDesc{
				ID: uint16(tgtIdx + 1), Width: w, Height: h,
				Storage: RDGStorageBlurOutput, Format: RDGFormatRGBA8Unorm, HasDraws: srcHasDraws,
				ParentTargetIdx: curTgt, TempSlotRect: roi, ROI: roi, ParentROI: parentROI,
			}
			pass := RDGPass{
				Kind: RDGPassComputeROIBlur, EffectPad: effPad, SpanStart: curSpan,
				LayerOpIdx: int32(opIdx), TargetIdx: tgtIdx, SecondaryTargetIdx: curTgt, DstTargetIdx: tgtIdx,
				BlurRadius: op.BlurRadius, ProgDir: op.ProgDir, ProgStartFrac: op.ProgStartFrac,
				CopyROI: roi, LayerBounds: op.Bounds,
			}
			if isExport {
				tgt.Storage, tgt.Format, tgt.ExportID, tgt.Persistent, tgt.Exportable = RDGStorageExport, RDGFormatBGRA8Unorm, op.ExportID, true, true
				pass.Kind, pass.EffectPad, pass.BlurRadius, pass.ProgDir, pass.ProgStartFrac, pass.EmitExportBarrier = RDGPassExport, 0, 0, [2]float32{}, 0, true
				if op.ExportOnly {
					pass.CullDomain, pass.CullRect = scene.CullTargetROI, roi
					if op.SpanIdx < numSpans {
						spCnt := op.SpanCount
						if spCnt == 0 {
							spCnt = 1
						}
						if op.SpanIdx+spCnt > numSpans {
							spCnt = numSpans - op.SpanIdx
						}
						if opIdx+1 < len(sc.LayerOps) && sc.LayerOps[opIdx+1].SpanIdx > op.SpanIdx && op.SpanIdx+spCnt > sc.LayerOps[opIdx+1].SpanIdx {
							spCnt = sc.LayerOps[opIdx+1].SpanIdx - op.SpanIdx
						}
						pass.SpanStart, pass.SpanCount = op.SpanIdx, spCnt
						curSpan = max(curSpan, op.SpanIdx+spCnt)
					}
				}
				tgt.HasDraws = !op.ExportOnly || pass.SpanCount > 0
			}
			dst.Targets, dst.Passes = append(dst.Targets, tgt), append(dst.Passes, pass)
		}
	}
	if numSpans > curSpan || len(sc.LayerOps) == 0 {
		dst.Passes = append(dst.Passes, RDGPass{Kind: RDGPassMainRender, SpanStart: curSpan, SpanCount: numSpans - curSpan, LayerOpIdx: -1, TargetIdx: -1, SecondaryTargetIdx: -1, DstTargetIdx: -1})
	}
	c.coalesceScratchPasses(dst)
	c.hoistScratchPrePasses(dst)
	dst.MainNeedsDepthPreserve = computeMainNeedsDepthPreserve(sc, dst)
}

func computeMainNeedsDepthPreserve(sc *scene.GPUScene, plan *RDGPlan) bool {
	seenMain := false
	brokeAfterMain := false
	nTargets := len(plan.Targets)
	for i := range plan.Passes {
		p := &plan.Passes[i]
		switch p.Kind {
		case RDGPassMainRender:
			isMain := p.TargetIdx < 0 || (int(p.TargetIdx) < nTargets && plan.Targets[p.TargetIdx].Memoryless)
			if isMain {
				if brokeAfterMain {
					return true
				}
				seenMain = true
			} else if seenMain {
				brokeAfterMain = true
			}
		case RDGPassLayerPush, RDGPassLayerPop:
			if brokeAfterMain {
				return true
			}
			seenMain = true
		case RDGPassComputeROIBlur:
			readsMain := p.SecondaryTargetIdx < 0 || (int(p.SecondaryTargetIdx) < nTargets && plan.Targets[p.SecondaryTargetIdx].Memoryless)
			if readsMain {
				// Opens and closes main pass even when Pass 0 (D3D12-04).
				seenMain = true
				brokeAfterMain = true
			} else if seenMain {
				brokeAfterMain = true
			}
		case RDGPassExport:
			exportOnly := sc != nil && p.LayerOpIdx >= 0 && int(p.LayerOpIdx) < len(sc.LayerOps) && sc.LayerOps[p.LayerOpIdx].ExportOnly
			if !exportOnly {
				// Non-ExportOnly opens and closes main pass even when Pass 0 (D3D12-04).
				seenMain = true
				brokeAfterMain = true
			} else if seenMain {
				brokeAfterMain = true
			}
		case RDGPassScratchGroup:
			dstIsMain := p.DstTargetIdx < 0 || (int(p.DstTargetIdx) < nTargets && plan.Targets[p.DstTargetIdx].Memoryless)
			if dstIsMain {
				if brokeAfterMain || p.Blend != scene.BlendNormal {
					return true
				}
				seenMain = true
			} else if seenMain {
				brokeAfterMain = true
			}
		}
	}
	return false
}
func padRectIf(enable bool, r geom.RectF, pad uint16) geom.RectF {
	if !enable || pad == 0 {
		return r
	}
	p := float64(pad)
	return geom.RectF{X: r.X - p, Y: r.Y - p, W: r.W + 2*p, H: r.H + 2*p}
}
func (c *RDGCompiler) coalesceScratchPasses(dst *RDGPlan) {
	ps := dst.Passes
	for i := 0; i+3 < len(ps); i++ {
		j := i
		for ; j+1 < len(ps) &&
			ps[j].Kind == RDGPassMainRender && ps[j].TargetIdx >= 0 && ps[j].DstTargetIdx == ps[j].TargetIdx && ps[j].SecondaryTargetIdx < 0 &&
			int(ps[j].TargetIdx) < len(dst.Targets) && !dst.Targets[ps[j].TargetIdx].Memoryless && !ps[j].UseScissoredPerGroup &&
			ps[j+1].Kind == RDGPassScratchGroup && ps[j+1].TargetIdx == ps[j].TargetIdx && ps[j+1].DstTargetIdx < 0 && ps[j+1].SecondaryTargetIdx < 0 && !ps[j+1].UseScissoredPerGroup; j += 2 {
			a, overlap := ps[j+1].CopyROI, false
			for k := i + 1; k < j && !overlap; k += 2 {
				b := ps[k].CopyROI
				overlap = a.X < b.X+b.W && a.X+a.W > b.X && a.Y < b.Y+b.H && a.Y+a.H > b.Y
			}
			if overlap {
				break
			}
		}
		if j-i >= 4 {
			c.tmpPasses = c.tmpPasses[:0]
			for k := i; k < j; k += 2 {
				c.tmpPasses = append(c.tmpPasses, ps[k])
			}
			for k := i + 1; k < j; k += 2 {
				c.tmpPasses = append(c.tmpPasses, ps[k])
			}
			copy(ps[i:j], c.tmpPasses)
			i = j - 1
		}
	}
}
func (c *RDGCompiler) hoistScratchPrePasses(dst *RDGPlan) {
	ps := dst.Passes
	firstRender := 0
	for firstRender < len(ps) && ps[firstRender].Kind == RDGPassGPUCull {
		firstRender++
	}
	batchStart := firstRender
	for batchStart < len(ps) && ps[batchStart].Kind == RDGPassMainRender && ps[batchStart].TargetIdx < 0 {
		batchStart++
	}
	if batchStart == firstRender || batchStart >= len(ps) {
		return
	}
	batchEnd := batchStart
	for batchEnd < len(ps) {
		p := &ps[batchEnd]
		if p.Kind != RDGPassMainRender || p.TargetIdx < 0 || int(p.TargetIdx) >= len(dst.Targets) ||
			dst.Targets[p.TargetIdx].Memoryless || p.UseScissoredPerGroup || p.SecondaryTargetIdx >= 0 || p.DstTargetIdx != p.TargetIdx {
			break
		}
		batchEnd++
	}
	if batchEnd == batchStart {
		return
	}
	// Move independent top-level ScratchRT pre-render passes before MainRender(mainFB) to avoid mid-frame mainFB Store+Load flush.
	c.tmpPasses = append(c.tmpPasses[:0], ps[batchStart:batchEnd]...)
	c.tmpPasses = append(c.tmpPasses, ps[firstRender:batchStart]...)
	copy(ps[firstRender:batchEnd], c.tmpPasses)
}
func clampAndPixels(r, bounds geom.RectF, scale float32) (geom.RectF, uint32, uint32) {
	if r.W <= 0 || r.H <= 0 {
		return geom.RectF{}, 0, 0
	}
	if bounds.W > 0 && bounds.H > 0 {
		x0, y0, x1, y1 := max(r.X, bounds.X), max(r.Y, bounds.Y), min(r.X+r.W, bounds.X+bounds.W), min(r.Y+r.H, bounds.Y+bounds.H)
		if x1 <= x0 || y1 <= y0 {
			return geom.RectF{}, 0, 0
		}
		r = geom.RectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
	}
	s := float64(scale)
	if s <= 0 {
		s = 1
	}
	// Snap CopyROI outward onto the exact physical pixel grid so offscreen RTs
	// (scratch atlas and per-group RTs) share the main framebuffer's pixel centers
	// and composite 1:1 (AtlasRect == CopyROI * scale) with zero subpixel shift or
	// stretch when opacity/effect layers settle and disappear.
	px0, py0 := math.Floor(r.X*s+1e-5), math.Floor(r.Y*s+1e-5)
	px1, py1 := math.Ceil((r.X+r.W)*s-1e-5), math.Ceil((r.Y+r.H)*s-1e-5)
	if bounds.W > 0 && bounds.H > 0 {
		bx0, by0 := math.Floor(bounds.X*s+1e-5), math.Floor(bounds.Y*s+1e-5)
		bx1, by1 := math.Ceil((bounds.X+bounds.W)*s-1e-5), math.Ceil((bounds.Y+bounds.H)*s-1e-5)
		px0, py0 = max(px0, bx0), max(py0, by0)
		px1, py1 = min(px1, bx1), min(py1, by1)
	}
	if px1 <= px0 {
		px1 = px0 + 1
	}
	if py1 <= py0 {
		py1 = py0 + 1
	}
	w, h := max(uint32(px1-px0), 1), max(uint32(py1-py0), 1)
	return geom.RectF{X: px0 / s, Y: py0 / s, W: float64(w) / s, H: float64(h) / s}, w, h
}
