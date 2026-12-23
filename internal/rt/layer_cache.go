package rt

import (
	"math"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

type cacheResourceEpochs struct {
	imagesWrite    uint64
	imagesEvict    uint64
	texturesWrite  uint64
	texturesEvict  uint64
	materialsWrite uint64
	materialsEvict uint64
	invalid        uint64
}

func snapshotCacheResourceEpochs(res gpu.Resources, invalidEpoch uint64) cacheResourceEpochs {
	ep := cacheResourceEpochs{invalid: invalidEpoch}
	if res.Images != nil {
		ep.imagesWrite = res.Images.WriteEpoch()
		ep.imagesEvict = res.Images.EvictEpoch()
	}
	if res.Textures != nil {
		ep.texturesWrite = res.Textures.WriteEpoch()
		ep.texturesEvict = res.Textures.EvictEpoch()
	}
	if res.Materials != nil {
		ep.materialsWrite = res.Materials.WriteEpoch()
		ep.materialsEvict = res.Materials.EvictEpoch()
	}
	return ep
}

const (
	cacheFNVOffset64 uint64 = 14695981039346656037
	cacheFNVPrime64  uint64 = 1099511628211
)

func cacheHashU32(h uint64, v uint32) uint64 {
	h ^= uint64(v)
	return h * cacheFNVPrime64
}

func cacheHashU64(h, v uint64) uint64 {
	h ^= v
	return h * cacheFNVPrime64
}

func cacheHashF32(h uint64, v float32) uint64 {
	if v == 0 {
		return cacheHashU32(h, 0)
	}
	return cacheHashU32(h, math.Float32bits(v))
}

func cacheHashQ(h uint64, v float32) uint64 {
	q := int32(math.Round(float64(v) * 256))
	return cacheHashU32(h, uint32(q))
}

// syncCachedLayers computes relative-space content fingerprints (CacheGen) and
// auto-bypass flags (LayerCacheBypass) for every LayerOpPush carrying a non-zero
// CacheKey. It returns immediately in O(len(LayerOps)) with zero allocations when
// no cached layers are present.
func syncCachedLayers(meta *SceneMeta, work *scene.GPUScene) {
	_, _ = syncCachedLayersWithResources(meta, work, cacheResourceEpochs{}, nil)
}

func syncCachedLayersWithResources(meta *SceneMeta, work *scene.GPUScene, resEpochs cacheResourceEpochs, grid *DirtyGrid) (changed int, damage geom.RectF) {
	if work == nil || len(work.LayerOps) == 0 {
		return 0, geom.RectF{}
	}
	hasCached := false
	for i := range work.LayerOps {
		if work.LayerOps[i].Kind == scene.LayerOpPush && work.LayerOps[i].CacheKey != 0 {
			hasCached = true
			break
		}
	}
	if !hasCached {
		return 0, geom.RectF{}
	}

	type openPush struct {
		opIdx     int
		startItem uint32
	}
	var stack [32]openPush
	depth := 0
	nSpans := len(work.Spans)
	nItems := uint32(len(work.Items))

	for opIdx := range work.LayerOps {
		op := &work.LayerOps[opIdx]
		switch op.Kind {
		case scene.LayerOpPush, scene.LayerOpEffect, scene.LayerOpMaskBegin:
			startItem := nItems
			if int(op.SpanIdx) < nSpans {
				startItem = work.Spans[op.SpanIdx].FirstItem
			}
			if depth < len(stack) {
				stack[depth] = openPush{opIdx: opIdx, startItem: startItem}
				depth++
			}
		case scene.LayerOpPop, scene.LayerOpMaskEnd:
			if depth == 0 {
				continue
			}
			depth--
			top := stack[depth]
			if op.Kind != scene.LayerOpPop {
				continue
			}
			pushOp := &work.LayerOps[top.opIdx]
			if pushOp.Kind != scene.LayerOpPush || pushOp.CacheKey == 0 {
				continue
			}
			endItem := nItems
			if int(op.SpanIdx) < nSpans {
				endItem = work.Spans[op.SpanIdx].FirstItem
			}
			if endItem < top.startItem {
				endItem = top.startItem
			}
			prevGen, prevFlags := pushOp.CacheGen, pushOp.CacheFlags
			syncOneCachedLayer(meta, work, top.opIdx, opIdx, top.startItem, endItem, resEpochs)
			if prevGen != 0 && (pushOp.CacheGen != prevGen || pushOp.CacheFlags != prevFlags) {
				changed++
				if pushOp.Bounds.W > 0 && pushOp.Bounds.H > 0 {
					damage = markSceneDamage(grid, damage, pushOp.Bounds)
				}
			}
		}
	}
	return changed, damage
}

func findLayerGeoXF(meta *SceneMeta, opIdx uint32) uint16 {
	if meta == nil {
		return 0
	}
	for i := range meta.LayerGeos {
		if meta.LayerGeos[i].OpIdx == opIdx {
			return meta.LayerGeos[i].XFIdx
		}
	}
	return 0
}

func syncOneCachedLayer(meta *SceneMeta, work *scene.GPUScene, pushIdx, popIdx int, startItem, endItem uint32, resEpochs cacheResourceEpochs) {
	pushOp := &work.LayerOps[pushIdx]
	pushOp.CacheFlags &^= scene.LayerCacheBypass

	if pushOp.Bounds.W <= 0 || pushOp.Bounds.H <= 0 {
		pushOp.CacheFlags |= scene.LayerCacheBypass
		return
	}

	// Check outer transform: rotated/sheared/perspective layers bypass cache so
	// hardware renders crisp transformed primitives directly.
	outerXFIdx := findLayerGeoXF(meta, uint32(pushIdx))
	osx, osy := float32(1), float32(1)
	if outerXFIdx != 0 && int(outerXFIdx) < len(work.Transforms) {
		xf := work.Transforms[outerXFIdx]
		if xf.IsAxisAligned == 0 || xf.IsPersp != 0 || math.Abs(float64(xf.H[0][0])) < 1e-4 || math.Abs(float64(xf.H[1][1])) < 1e-4 {
			pushOp.CacheFlags |= scene.LayerCacheBypass
			return
		}
		osx, osy = xf.H[0][0], xf.H[1][1]
	}

	// Any nested backdrop layer inside the cached subtree depends on pixels behind
	// the card and must bypass static caching.
	for i := pushIdx + 1; i < popIdx; i++ {
		if work.LayerOps[i].Kind == scene.LayerOpBackdrop {
			pushOp.CacheFlags |= scene.LayerCacheBypass
			return
		}
	}

	ox, oy := float32(pushOp.Bounds.X), float32(pushOp.Bounds.Y)
	invOSX, invOSY := 1.0/osx, 1.0/osy

	h := cacheFNVOffset64
	h = cacheHashU64(h, work.CurveVersion)
	h = cacheHashU64(h, work.MetricVersion)
	h = cacheHashU64(h, work.BrushVersion)
	h = cacheHashU32(h, endItem-startItem)

	// Mix nested layer ops (excluding the cached layer's own outer Opacity/Blend/ColorFilter).
	for i := pushIdx + 1; i < popIdx; i++ {
		nop := work.LayerOps[i]
		h = cacheHashU32(h, uint32(nop.Kind)|(uint32(nop.Blend)<<8)|(uint32(nop.Mask)<<16)|(uint32(nop.EffectPad)<<24))
		h = cacheHashF32(h, nop.Opacity)
		h = cacheHashF32(h, nop.BlurRadius)
		for k := range 4 {
			h = cacheHashF32(h, nop.ColorFilter[k])
		}
		if nop.Bounds.W > 0 || nop.Bounds.H > 0 {
			h = cacheHashQ(h, (float32(nop.Bounds.X)-ox)*invOSX)
			h = cacheHashQ(h, (float32(nop.Bounds.Y)-oy)*invOSY)
			h = cacheHashQ(h, float32(nop.Bounds.W)*invOSX)
			h = cacheHashQ(h, float32(nop.Bounds.H)*invOSY)
		}
	}

	// Mix all items inside [startItem, endItem) in coordinates normalized relative
	// to the cached layer's outer bounds & scale so pure translation, opacity fades,
	// and (for CacheScaled) smooth scaling produce an identical content fingerprint.
	usesImages := false
	usesTextures := false
	usesMaterials := false
	for slot := startItem; slot < endItem && int(slot) < len(work.Items); slot++ {
		it := work.Items[slot]
		kind, pid, aux := scene.UnpackItemKind(it.Kind)
		if kind == scene.KindBackdrop {
			pushOp.CacheFlags |= scene.LayerCacheBypass
			return
		}
		xfIdx, flags := scene.UnpackXFFlags(it.XFFlags)
		h = cacheHashU32(h, uint32(kind)|(uint32(aux)<<8)|(uint32(flags)<<16))
		if xfIdx == 0 {
			h = cacheHashQ(h, (it.Geom[0]-ox)*invOSX)
			h = cacheHashQ(h, (it.Geom[1]-oy)*invOSY)
		} else {
			h = cacheHashF32(h, it.Geom[0])
			h = cacheHashF32(h, it.Geom[1])
		}
		if kind != scene.KindGlyphRun {
			h = cacheHashF32(h, it.Geom[2])
			h = cacheHashF32(h, it.Geom[3])
		} else {
			h = cacheHashF32(h, it.Geom[3]) // chunkLen
		}
		for k := range 4 {
			h = cacheHashF32(h, it.Color0[k])
		}
		if kind != scene.KindGlyphRun {
			for k := range 4 {
				h = cacheHashF32(h, it.Param[k])
			}
		} else {
			h = cacheHashF32(h, it.Param[1])
			h = cacheHashF32(h, it.Param[2])
			h = cacheHashF32(h, it.Param[3])
		}
		h = cacheHashF32(h, it.Extra0)

		// Relative transform (invariant across outer translation and scaling).
		if xfIdx != 0 && int(xfIdx) < len(work.Transforms) {
			xf := work.Transforms[xfIdx]
			h = cacheHashU32(h, xf.IsPersp|(xf.IsAxisAligned<<1))
			h = cacheHashQ(h, xf.H[0][0]*invOSX)
			h = cacheHashQ(h, xf.H[0][1]*invOSX)
			h = cacheHashQ(h, (xf.H[0][3]-ox)*invOSX)
			h = cacheHashQ(h, xf.H[1][0]*invOSY)
			h = cacheHashQ(h, xf.H[1][1]*invOSY)
			h = cacheHashQ(h, (xf.H[1][3]-oy)*invOSY)
			if xf.IsPersp != 0 {
				h = cacheHashF32(h, xf.H[2][0])
				h = cacheHashF32(h, xf.H[2][1])
				h = cacheHashF32(h, xf.H[2][3])
			}
		}

		if flags&scene.FlagParamColor != 0 && pid > 0 && int(pid) < len(work.Params) {
			p := work.Params[pid]
			for k := range 4 {
				h = cacheHashF32(h, p.Color[k])
			}
		} else if kind == scene.KindGradient || kind == scene.KindImage || kind == scene.KindCustom {
			h = cacheHashU32(h, uint32(pid))
		}
		if kind == scene.KindGlyphRun {
			firstG := math.Float32bits(it.Param[0])
			countG := uint32(it.Param[1])
			for gi := firstG; gi < firstG+countG && int(gi) < len(work.Glyphs); gi++ {
				g := work.Glyphs[gi]
				h = cacheHashU32(h, uint32(uint16(g.DXQ4))|(uint32(uint16(g.DYQ4))<<16))
				h = cacheHashU32(h, uint32(g.MetricIdx)|(uint32(g.Flags)<<16))
			}
		}
		if kind == scene.KindImage {
			if flags&scene.FlagExternalTex != 0 {
				usesTextures = true
			} else {
				usesImages = true
			}
		}
		if kind == scene.KindCustom {
			usesMaterials = true
			matID, bindID := scene.ResolveCustomItem(work, slot)
			h = cacheHashU32(h, uint32(matID))
			if int(bindID) > 0 && int(bindID) < len(work.CustomBindings) {
				cb := work.CustomBindings[bindID]
				if cb.Flags&scene.CustomBindBackdrop != 0 {
					pushOp.CacheFlags |= scene.LayerCacheBypass
					return
				}
				h = cacheHashU32(h, cb.Flags)
				h = cacheHashF32(h, cb.BackdropBlur)
				for k := range 4 {
					h = cacheHashU32(h, uint32(cb.Tex[k]))
					if cb.Tex[k] != 0 {
						usesTextures = true
					}
				}
			}
			// Custom shader uniforms u1/u2 occupy work.Params[pid].{Color,Scalars}.
			if pid > 0 && int(pid) < len(work.Params) {
				p := work.Params[pid]
				for c := range 4 {
					h = cacheHashF32(h, p.Color[c])
				}
				for c := range 4 {
					h = cacheHashF32(h, p.Scalars[c])
				}
			}
		}
		if it.ClipIdx >= 0 {
			h = mixRelativeClipChain(h, work, it.ClipIdx, pushOp.Bounds, ox, oy, invOSX, invOSY)
		}
	}

	if usesImages {
		h = cacheHashU64(h, resEpochs.imagesWrite)
		h = cacheHashU64(h, resEpochs.imagesEvict)
	}
	if usesTextures {
		h = cacheHashU64(h, resEpochs.texturesWrite)
		h = cacheHashU64(h, resEpochs.texturesEvict)
	}
	if usesMaterials {
		h = cacheHashU64(h, resEpochs.materialsWrite)
		h = cacheHashU64(h, resEpochs.materialsEvict)
	}
	if usesImages || usesTextures || usesMaterials {
		h = cacheHashU64(h, resEpochs.invalid)
	}

	if h == 0 {
		h = 1
	}
	pushOp.CacheGen = h
}

func mixRelativeClipChain(h uint64, work *scene.GPUScene, clipIdx int32, layerBounds geom.RectF, ox, oy, invOSX, invOSY float32) uint64 {
	idx := clipIdx
	for depth := 0; depth < 32 && idx >= 0 && int(idx) < len(work.Clips); depth++ {
		cn := work.Clips[idx]
		idx = cn.ParentIdx
		rect := geom.RectF{X: float64(cn.Rect[0]), Y: float64(cn.Rect[1]), W: float64(cn.Rect[2]), H: float64(cn.Rect[3])}
		world := rect
		if cn.XFIdx >= 0 && int(cn.XFIdx) < len(work.Transforms) {
			if pr, ok := scene.ProjectRectH(work.Transforms[cn.XFIdx], rect); ok {
				world = pr
			}
		}
		// An axis-aligned rectangular clip that fully encloses the cached layer
		// crops zero pixels of it; skip mixing so scrolling within a viewport
		// keeps cache hits steady until the card actually meets the clip edge.
		hasRadii := cn.Radii[0] > 0 || cn.Radii[1] > 0 || cn.Radii[2] > 0 || cn.Radii[3] > 0
		if !hasRadii && cn.Flags&uint32(scene.ClipFlagAxisRect) != 0 &&
			world.X <= layerBounds.X+1e-3 && world.Y <= layerBounds.Y+1e-3 &&
			world.X+world.W >= layerBounds.X+layerBounds.W-1e-3 &&
			world.Y+world.H >= layerBounds.Y+layerBounds.H-1e-3 {
			continue
		}
		h = cacheHashU32(h, cn.Flags)
		h = cacheHashQ(h, (float32(world.X)-ox)*invOSX)
		h = cacheHashQ(h, (float32(world.Y)-oy)*invOSY)
		h = cacheHashQ(h, float32(world.W)*invOSX)
		h = cacheHashQ(h, float32(world.H)*invOSY)
		for k := range 4 {
			h = cacheHashQ(h, cn.Radii[k])
		}
	}
	return h
}
