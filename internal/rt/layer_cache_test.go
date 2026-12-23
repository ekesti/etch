package rt

import (
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/gpu/software"
)

func TestLayerCacheCustomParamScalarsAndNoNeighborBleed(t *testing.T) {
	var cacheOpIdx int32
	var customPID, neighborPID1, neighborPID2 scene.ParamID
	sc, meta := testBuildScene(1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1, CacheKey: 101, Bounds: geom.RectF{X: 10, Y: 10, W: 80, H: 40}})
		cacheOpIdx = enc.LastLayerOpIdx()
		customPID = enc.AllocParam(scene.ParamEntry{
			Color:   [4]float32{1, 2, 3, 4},
			Scalars: [4]float32{5, 6, 7, 8},
		})
		enc.EmitItem(scene.KindCustom, customPID, 0, scene.PackXFFlags(0, 0),
			[4]float32{10, 10, 80, 40}, [4]float32{1, 1, 1, 1}, [4]float32{0.1, 0.2, 0.3, 0.4}, 0,
			[4]float32{10, 10, 90, 50}, scene.PackCustomRef(1, 0))
		enc.PopLayer()

		// Neighboring ParamEntries right after customPID (belonging to unrelated sibling items).
		neighborPID1 = enc.AllocParam(scene.ParamEntry{Color: [4]float32{0.2, 0.2, 0.2, 1}})
		neighborPID2 = enc.AllocParam(scene.ParamEntry{Color: [4]float32{0.3, 0.3, 0.3, 1}})
		enc.FillRect(geom.RectF{X: 120, Y: 10, W: 40, H: 40}, [4]float32{}, [4]float32{1, 1, 1, 1}, neighborPID1, scene.KindRect, scene.BucketUnified)
		enc.FillRect(geom.RectF{X: 170, Y: 10, W: 40, H: 40}, [4]float32{}, [4]float32{1, 1, 1, 1}, neighborPID2, scene.KindRect, scene.BucketUnified)
	})

	if customPID == 0 || neighborPID1 != customPID+1 || neighborPID2 != customPID+2 {
		t.Fatalf("unexpected param slots: custom=%d n1=%d n2=%d", customPID, neighborPID1, neighborPID2)
	}
	gen0 := sc.LayerOps[cacheOpIdx].CacheGen
	if gen0 == 0 {
		t.Fatal("expected non-zero initial CacheGen")
	}

	// Mutating unrelated neighbor ParamEntries (pid+1, pid+2) must NOT invalidate custom layer cache.
	sc.Params[neighborPID1].Color[0] = 0.99
	sc.Params[neighborPID2].Color[3] = 0.11
	syncCachedLayers(meta, sc)
	if got := sc.LayerOps[cacheOpIdx].CacheGen; got != gen0 {
		t.Fatalf("neighbor ParamEntry mutation spuriously changed CacheGen: got %d, want %d", got, gen0)
	}

	// Mutating Params[customPID].Scalars (uniforms[2]) MUST invalidate CacheGen.
	sc.Params[customPID].Scalars[2] = 99.5
	syncCachedLayers(meta, sc)
	gen1 := sc.LayerOps[cacheOpIdx].CacheGen
	if gen1 == gen0 {
		t.Fatalf("Params[pid].Scalars mutation did not change CacheGen (remained %d)", gen0)
	}

	// Mutating Params[customPID].Color (uniforms[1]) MUST also invalidate CacheGen.
	sc.Params[customPID].Color[1] = 42.0
	syncCachedLayers(meta, sc)
	gen2 := sc.LayerOps[cacheOpIdx].CacheGen
	if gen2 == gen1 || gen2 == gen0 {
		t.Fatalf("Params[pid].Color mutation did not change CacheGen (gen0=%d gen1=%d gen2=%d)", gen0, gen1, gen2)
	}

	// Zero heap allocations on steady syncCachedLayersWithResources.
	if allocs := testing.AllocsPerRun(200, func() {
		_, _ = syncCachedLayersWithResources(meta, sc, cacheResourceEpochs{}, nil)
	}); allocs != 0 {
		t.Fatalf("expected 0 allocs in syncCachedLayersWithResources, got %v", allocs)
	}
}

func TestLayerCacheShaderUniformChannelScalarsInvalidation(t *testing.T) {
	surf := NewSurface(nil, 400, 300, 1)
	defer surf.Destroy()

	chScalar := surf.CreateChannel(ChanConst, 1.0)
	var cacheOpIdx int32
	testCommitSurface(surf, 1, 1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1, CacheKey: 202, Bounds: geom.RectF{X: 10, Y: 10, W: 80, H: 40}})
		cacheOpIdx = enc.LastLayerOpIdx()
		pid := enc.AllocParam(scene.ParamEntry{
			Color:   [4]float32{1, 0, 0, 1},
			Scalars: [4]float32{1, 2, 3, 4},
		})
		it := enc.EmitItem(scene.KindCustom, pid, 0, scene.PackXFFlags(0, 0),
			[4]float32{10, 10, 80, 40}, [4]float32{1, 1, 1, 1}, [4]float32{}, 0,
			[4]float32{10, 10, 90, 50}, scene.PackCustomRef(1, 0))
		enc.BindChannel(ChannelBind{
			TargetKind:  TargetShaderUniform,
			TargetSlot:  uint32(pid),
			ItemSlot:    it.Slot,
			UniformSlot: 10, // Params[pid].Scalars[2]
			Channel:     chScalar,
			Bounds:      geom.RectF{X: 10, Y: 10, W: 80, H: 40},
		})
		enc.PopLayer()
	})

	if _, err := surf.StepFrame(16*time.Millisecond, 16*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 1: %v", err)
	}
	gen1 := surf.WorkScene().LayerOps[cacheOpIdx].CacheGen

	surf.SetChannel(chScalar, 7.25)
	if _, err := surf.StepFrame(16*time.Millisecond, 32*time.Millisecond); err != nil {
		t.Fatalf("StepFrame 2: %v", err)
	}
	gen2 := surf.WorkScene().LayerOps[cacheOpIdx].CacheGen
	if gen2 == gen1 {
		t.Fatalf("TargetShaderUniform Scalars[2] mutation left CacheGen unchanged (%d)", gen1)
	}
}

func TestLayerCacheResourceEpochsAndSelectiveInvalidation(t *testing.T) {
	sr := software.NewRenderer(320, 120, 1)
	defer sr.Destroy()

	surf := NewSurface(sr, 320, 120, 1)
	defer surf.Destroy()

	imgCache := gpu.NewImageCache(1 << 20)
	texReg := gpu.NewTextureRegistry()
	matReg := gpu.NewMaterialRegistry()

	redPix := []byte{
		255, 0, 0, 255, 255, 0, 0, 255,
		255, 0, 0, 255, 255, 0, 0, 255,
	}
	greenPix := []byte{
		0, 255, 0, 255, 0, 255, 0, 255,
		0, 255, 0, 255, 0, 255, 0, 255,
	}
	imgH, ok := imgCache.AllocHandle(2, 2, 8, gpu.FormatRGBA8Premul, redPix)
	if !ok {
		t.Fatal("AllocHandle failed")
	}
	imgID, _ := gpu.ImageHandleParts(imgH)
	texH, ok := texReg.Register(gpu.ExternalTextureDesc{Width: 2, Height: 2, Kind: gpu.ExternalHandleSoftwareBuffer, Format: gpu.TexFormatRGBA8Premul})
	if !ok {
		t.Fatal("TextureRegistry.Register failed")
	}
	matH, ok := matReg.Register(gpu.MaterialDesc{Name: "custom_mat"})
	if !ok {
		t.Fatal("MaterialRegistry.Register failed")
	}
	surf.SetResources(gpu.Resources{Images: imgCache, Textures: texReg, Materials: matReg})

	var opVec, opImg, opExtTex, opCustomTex, opCustomMat int32
	testCommitSurface(surf, 1, 1, 320, 120, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
		// Layer A: pure vector rect (must stay cache-hit across all image/texture/material updates).
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1, CacheKey: 1, Bounds: geom.RectF{X: 0, Y: 0, W: 40, H: 40}})
		opVec = enc.LastLayerOpIdx()
		enc.FillRect(geom.RectF{X: 0, Y: 0, W: 40, H: 40}, [4]float32{}, [4]float32{0.2, 0.4, 0.8, 1}, 0, scene.KindRect, scene.BucketUnified)
		enc.PopLayer()

		// Layer B: cached ImageCache KindImage (rendered in software backend too).
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1, CacheKey: 2, Bounds: geom.RectF{X: 50, Y: 0, W: 40, H: 40}})
		opImg = enc.LastLayerOpIdx()
		enc.EmitItem(scene.KindImage, scene.ParamID(imgID), 0, scene.PackXFFlags(0, 0),
			[4]float32{50, 0, 40, 40}, [4]float32{1, 1, 1, 1}, [4]float32{0, 0, 1, 1}, 0,
			[4]float32{50, 0, 90, 40}, scene.BucketUnified)
		enc.PopLayer()

		// Layer C: cached external-texture KindImage (FlagExternalTex).
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1, CacheKey: 3, Bounds: geom.RectF{X: 100, Y: 0, W: 40, H: 40}})
		opExtTex = enc.LastLayerOpIdx()
		enc.EmitItem(scene.KindImage, scene.ParamID(gpu.TextureID(texH)), 0, scene.PackXFFlags(0, scene.FlagExternalTex),
			[4]float32{100, 0, 40, 40}, [4]float32{1, 1, 1, 1}, [4]float32{0, 0, 1, 1}, 0,
			[4]float32{100, 0, 140, 40}, scene.BucketUnified)
		enc.PopLayer()

		// Layer D: cached KindCustom referencing external texture via CustomTexBinding.Tex.
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1, CacheKey: 4, Bounds: geom.RectF{X: 150, Y: 0, W: 40, H: 40}})
		opCustomTex = enc.LastLayerOpIdx()
		bindID := enc.AllocCustomBinding(scene.CustomTexBinding{Tex: [gpu.MaxCustomTextures]uint16{gpu.TextureID(texH)}})
		enc.EmitItem(scene.KindCustom, 0, 0, scene.PackXFFlags(0, 0),
			[4]float32{150, 0, 40, 40}, [4]float32{1, 1, 1, 1}, [4]float32{}, 0,
			[4]float32{150, 0, 190, 40}, scene.PackCustomRef(gpu.MaterialID(matH), bindID))
		enc.PopLayer()

		// Layer E: cached KindCustom with material only (no external textures).
		enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1, CacheKey: 5, Bounds: geom.RectF{X: 200, Y: 0, W: 40, H: 40}})
		opCustomMat = enc.LastLayerOpIdx()
		enc.EmitItem(scene.KindCustom, 0, 0, scene.PackXFFlags(0, 0),
			[4]float32{200, 0, 40, 40}, [4]float32{1, 1, 1, 1}, [4]float32{}, 0,
			[4]float32{200, 0, 240, 40}, scene.PackCustomRef(gpu.MaterialID(matH), 0))
		enc.PopLayer()
	})

	now := 16 * time.Millisecond
	rendered, err := surf.StepFrame(16*time.Millisecond, now)
	if err != nil || !rendered {
		t.Fatalf("initial StepFrame failed: rendered=%v err=%v", rendered, err)
	}

	readPixel := func(x, y int) (r, g, b, a uint8) {
		pix := make([]byte, 320*120*4)
		stride, _, _, ok := sr.Readback(pix)
		if !ok {
			t.Fatal("Readback failed")
		}
		off := y*stride + x*4
		return pix[off], pix[off+1], pix[off+2], pix[off+3]
	}
	if r, g, _, _ := readPixel(70, 20); r < 240 || g > 10 {
		t.Fatalf("expected red cached image pixel at (70,20), got r=%d g=%d", r, g)
	}

	gens := func() (vec, img, ext, ctex, cmat uint64) {
		ops := surf.WorkScene().LayerOps
		return ops[opVec].CacheGen, ops[opImg].CacheGen, ops[opExtTex].CacheGen, ops[opCustomTex].CacheGen, ops[opCustomMat].CacheGen
	}
	vec0, img0, ext0, ctex0, cmat0 := gens()

	// 1. In-place ImageCache.UpdateHandle WITHOUT InvalidateResources: must re-rasterize cached
	//    image to green while leaving vector, external texture, and custom material layers untouched!
	if err := imgCache.UpdateHandle(imgH, 2, 2, 8, gpu.FormatRGBA8Premul, greenPix); err != nil {
		t.Fatalf("UpdateHandle: %v", err)
	}
	now += 16 * time.Millisecond
	rendered, err = surf.StepFrame(16*time.Millisecond, now)
	if err != nil || !rendered {
		t.Fatalf("post-UpdateHandle StepFrame: rendered=%v err=%v", rendered, err)
	}
	vec1, img1, ext1, ctex1, cmat1 := gens()
	if vec1 != vec0 || ext1 != ext0 || ctex1 != ctex0 || cmat1 != cmat0 {
		t.Fatalf("unrelated layers invalidated on ImageCache.UpdateHandle: vec=%v ext=%v ctex=%v cmat=%v",
			vec1 != vec0, ext1 != ext0, ctex1 != ctex0, cmat1 != cmat0)
	}
	if img1 == img0 {
		t.Fatalf("ImageCache cached layer kept stale CacheGen=%d after UpdateHandle", img0)
	}
	if r, g, _, _ := readPixel(70, 20); g < 240 || r > 10 {
		t.Fatalf("cached image layer rendered stale red pixels after in-place update: got r=%d g=%d", r, g)
	}

	// 1b. Surface.InvalidateResources alone: invalidates resource-backed cached layers (image/ext/custom)
	//     while keeping pure vector cached layer untouched!
	if err := imgCache.UpdateHandle(imgH, 2, 2, 8, gpu.FormatRGBA8Premul, redPix); err != nil {
		t.Fatalf("UpdateHandle back to red: %v", err)
	}
	surf.InvalidateResources()
	now += 16 * time.Millisecond
	rendered, err = surf.StepFrame(16*time.Millisecond, now)
	if err != nil || !rendered {
		t.Fatalf("post-InvalidateResources StepFrame: rendered=%v err=%v", rendered, err)
	}
	vec1b, img1b, ext1b, ctex1b, cmat1b := gens()
	if vec1b != vec1 {
		t.Fatalf("pure vector cached layer invalidated on InvalidateResources: %d -> %d", vec1, vec1b)
	}
	if img1b == img1 || ext1b == ext1 || ctex1b == ctex1 || cmat1b == cmat1 {
		t.Fatalf("InvalidateResources failed to invalidate resource-backed cached layers: img=%v ext=%v ctex=%v cmat=%v",
			img1b != img1, ext1b != ext1, ctex1b != ctex1, cmat1b != cmat1)
	}
	if r, g, _, _ := readPixel(70, 20); r < 240 || g > 10 {
		t.Fatalf("expected red pixel after InvalidateResources re-raster, got r=%d g=%d", r, g)
	}
	vec1, img1, ext1, ctex1, cmat1 = vec1b, img1b, ext1b, ctex1b, cmat1b

	// 2. TextureRegistry.Update WITHOUT InvalidateResources: must invalidate external texture
	//    and custom-texture layers ONLY (not vector, ImageCache, or textureless custom material).
	texH, ok = texReg.Update(texH, gpu.ExternalTextureDesc{Width: 2, Height: 2, Kind: gpu.ExternalHandleSoftwareBuffer, Format: gpu.TexFormatRGBA8Premul})
	if !ok {
		t.Fatal("TextureRegistry.Update failed")
	}
	now += 16 * time.Millisecond
	rendered, err = surf.StepFrame(16*time.Millisecond, now)
	if err != nil || !rendered {
		t.Fatalf("post-TextureRegistry.Update StepFrame: rendered=%v err=%v", rendered, err)
	}
	vec2, img2, ext2, ctex2, cmat2 := gens()
	if vec2 != vec1 || img2 != img1 || cmat2 != cmat1 {
		t.Fatalf("unrelated layers changed on TextureRegistry.Update: vec=%v img=%v cmat=%v", vec2 != vec1, img2 != img1, cmat2 != cmat1)
	}
	if ext2 == ext1 || ctex2 == ctex1 {
		t.Fatalf("TextureRegistry.Update did not invalidate external/custom-tex cached layers: ext=%v ctex=%v", ext2 != ext1, ctex2 != ctex1)
	}

	// 3. MaterialRegistry.Update WITHOUT InvalidateResources: must invalidate custom material layers ONLY.
	matH, ok = matReg.Update(matH, gpu.MaterialDesc{Name: "custom_mat_v2"})
	if !ok {
		t.Fatal("MaterialRegistry.Update failed")
	}
	now += 16 * time.Millisecond
	rendered, err = surf.StepFrame(16*time.Millisecond, now)
	if err != nil || !rendered {
		t.Fatalf("post-MaterialRegistry.Update StepFrame: rendered=%v err=%v", rendered, err)
	}
	vec3, img3, ext3, ctex3, cmat3 := gens()
	if vec3 != vec2 || img3 != img2 || ext3 != ext2 {
		t.Fatalf("non-material layers changed on MaterialRegistry.Update: vec=%v img=%v ext=%v", vec3 != vec2, img3 != img2, ext3 != ext2)
	}
	if ctex3 == ctex2 || cmat3 == cmat2 {
		t.Fatalf("MaterialRegistry.Update did not invalidate custom layers: ctex=%v cmat=%v", ctex3 != ctex2, cmat3 != cmat2)
	}

	// 4. MaterialRegistry.DeleteHandle (bumps EvictEpoch only) WITHOUT InvalidateResources: must also invalidate custom layers.
	if !matReg.DeleteHandle(matH) {
		t.Fatal("MaterialRegistry.DeleteHandle failed")
	}
	now += 16 * time.Millisecond
	rendered, err = surf.StepFrame(16*time.Millisecond, now)
	if err != nil || !rendered {
		t.Fatalf("post-MaterialRegistry.DeleteHandle StepFrame: rendered=%v err=%v", rendered, err)
	}
	vec4, img4, ext4, ctex4, cmat4 := gens()
	if vec4 != vec3 || img4 != img3 || ext4 != ext3 {
		t.Fatalf("non-material layers changed on MaterialRegistry.DeleteHandle")
	}
	if ctex4 == ctex3 || cmat4 == cmat3 {
		t.Fatalf("MaterialRegistry.DeleteHandle (EvictEpoch) did not invalidate custom layers")
	}

	// 5. Next idle StepFrame must idle-skip cleanly with zero spurious renders.
	now += 16 * time.Millisecond
	rendered, err = surf.StepFrame(16*time.Millisecond, now)
	if err != nil || rendered {
		t.Fatalf("expected idle skip after epochs settled, got rendered=%v err=%v", rendered, err)
	}
}

func TestLayerCacheTailMaterializeNoSpuriousPrefixDamageAndMergeResourcesSwap(t *testing.T) {
	sr := software.NewRenderer(500, 120, 1)
	defer sr.Destroy()

	surf := NewSurface(sr, 500, 120, 1)
	defer surf.Destroy()

	imgCache1 := gpu.NewImageCache(1 << 20)
	redPix := []byte{255, 0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255, 255, 0, 0, 255}
	imgH1, ok := imgCache1.AllocHandle(2, 2, 8, gpu.FormatRGBA8Premul, redPix)
	if !ok {
		t.Fatal("AllocHandle failed")
	}
	imgID1, _ := gpu.ImageHandleParts(imgH1)
	surf.SetResources(gpu.Resources{Images: imgCache1})

	enc := NewEncoder()
	var opImg, opVec int32

	// Initial full commit with Segment 1 (retained prefix holding cached image + vector layers)
	// and Segment 2 (tail segment on the right).
	txn1 := surf.BeginScene()
	txn1.Gen = 1
	txn1.LayoutWidth, txn1.LayoutHeight, txn1.Scale = 500, 120, 1
	txn1.FullReplace, txn1.HasExplicitDamage = true, true
	txn1.Order = []OrderEntry{{ID: 1, BaseClip: scene.ClipNone}, {ID: 2, BaseClip: scene.ClipNone}}
	enc.BeginScene(txn1, true)
	enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1, CacheKey: 11, Bounds: geom.RectF{X: 10, Y: 10, W: 40, H: 40}})
	opImg = enc.LastLayerOpIdx()
	enc.EmitItem(scene.KindImage, scene.ParamID(imgID1), 0, scene.PackXFFlags(0, 0),
		[4]float32{10, 10, 40, 40}, [4]float32{1, 1, 1, 1}, [4]float32{0, 0, 1, 1}, 0,
		[4]float32{10, 10, 50, 50}, scene.BucketUnified)
	enc.PopLayer()
	enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 1, CacheKey: 12, Bounds: geom.RectF{X: 60, Y: 10, W: 40, H: 40}})
	opVec = enc.LastLayerOpIdx()
	enc.FillRect(geom.RectF{X: 60, Y: 10, W: 40, H: 40}, [4]float32{}, [4]float32{0.3, 0.5, 0.9, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.PopLayer()
	enc.CommitSegment(1, 0, 0, false, false, nil)
	enc.FillRect(geom.RectF{X: 350, Y: 10, W: 40, H: 40}, [4]float32{}, [4]float32{0.2, 0.8, 0.2, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.CommitSegment(2, 350, 10, false, false, nil)
	enc.EndScene()
	surf.CommitScene(txn1)

	now := 16 * time.Millisecond
	if _, err := surf.StepFrame(16*time.Millisecond, now); err != nil {
		t.Fatalf("StepFrame 1: %v", err)
	}
	imgGen1 := surf.WorkScene().LayerOps[opImg].CacheGen
	vecGen1 := surf.WorkScene().LayerOps[opVec].CacheGen

	// Tail materialization (prefixLen=1: Segment 2 overflows itemCap -> materializeFrom(1))
	// with UNCHANGED resources must NOT spuriously dirty untouched prefix Segment 1!
	txn2 := surf.BeginScene()
	txn2.Gen = 2
	txn2.LayoutWidth, txn2.LayoutHeight, txn2.Scale = 500, 120, 1
	txn2.HasExplicitDamage = true
	txn2.Order = []OrderEntry{{ID: 1, BaseClip: scene.ClipNone}, {ID: 2, BaseClip: scene.ClipNone}}
	enc.BeginScene(txn2, false)
	enc.FillRect(geom.RectF{X: 350, Y: 10, W: 40, H: 40}, [4]float32{}, [4]float32{0.2, 0.8, 0.2, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.FillRect(geom.RectF{X: 400, Y: 10, W: 40, H: 40}, [4]float32{}, [4]float32{0.9, 0.8, 0.2, 1}, 0, scene.KindRect, scene.BucketUnified)
	enc.CommitSegment(2, 350, 10, false, false, nil)
	enc.EndScene()
	res2 := surf.CommitScene(txn2)
	if res2.FullMaterialize || !res2.AnyChange {
		t.Fatalf("expected tail materializeFrom (FullMaterialize=false, AnyChange=true), got %+v", res2)
	}
	if len(surf.WorkScene().Items) < 4 {
		t.Fatalf("expected Segment 2 tail growth materialized, got %d items", len(surf.WorkScene().Items))
	}
	if got := surf.WorkScene().LayerOps[opImg].CacheGen; got != imgGen1 {
		t.Fatalf("untouched prefix image CacheGen changed across tail materialization: got %d, want %d", got, imgGen1)
	}
	// Verify pending dirty rects do NOT touch prefix cached image bounds [10..50, 10..50].
	if surf.dirty.pending.full {
		t.Fatal("tail materialization unexpectedly marked full frame dirty")
	}
	for i := 0; i < surf.dirty.pending.count; i++ {
		r := surf.dirty.pending.rects[i]
		if r.X < 100 {
			t.Fatalf("spurious prefix damage on untouched cached layer during tail materialization: %+v", surf.dirty.pending.rects[:surf.dirty.pending.count])
		}
	}
	now += 16 * time.Millisecond
	if _, err := surf.StepFrame(16*time.Millisecond, now); err != nil {
		t.Fatalf("StepFrame 2: %v", err)
	}

	// Swapping txn.Resources.Images to a fresh ImageCache (even with WriteEpoch == 0) via
	// mergeResources must bump resourceEpoch, set res.AnyChange, and invalidate ONLY image cache!
	imgCache2 := gpu.NewImageCache(1 << 20)
	txn3 := surf.BeginScene()
	txn3.Gen = 3
	txn3.LayoutWidth, txn3.LayoutHeight, txn3.Scale = 500, 120, 1
	txn3.HasExplicitDamage = true
	txn3.Resources = gpu.Resources{Images: imgCache2}
	enc.BeginScene(txn3, false)
	enc.EndScene()
	res3 := surf.CommitScene(txn3)
	if !res3.AnyChange {
		t.Fatal("expected CommitScene with swapped txn.Resources.Images to report AnyChange=true")
	}
	if got := surf.WorkScene().LayerOps[opImg].CacheGen; got == imgGen1 {
		t.Fatalf("swapping txn.Resources.Images via mergeResources did not invalidate image CacheGen (%d)", imgGen1)
	}
	if got := surf.WorkScene().LayerOps[opVec].CacheGen; got != vecGen1 {
		t.Fatalf("swapping txn.Resources.Images spuriously invalidated pure vector CacheGen: %d -> %d", vecGen1, got)
	}
}
