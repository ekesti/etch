package d3d12

import (
	"strings"
	"testing"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

func TestSceneABISizesAndOffsets(t *testing.T) {
	if got := unsafe.Sizeof(scene.Item{}); got != 64 {
		t.Fatalf("sizeof(scene.Item) = %d, want 64", got)
	}
	if got := unsafe.Sizeof(scene.CullBounds{}); got != 32 {
		t.Fatalf("sizeof(scene.CullBounds) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(scene.TransformGPU{}); got != 112 {
		t.Fatalf("sizeof(scene.TransformGPU) = %d, want 112", got)
	}
	if got := unsafe.Sizeof(scene.ParamEntry{}); got != 32 {
		t.Fatalf("sizeof(scene.ParamEntry) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(scene.ClipNode{}); got != 48 {
		t.Fatalf("sizeof(scene.ClipNode) = %d, want 48", got)
	}
	if got := unsafe.Sizeof(scene.GlyphInst{}); got != 8 {
		t.Fatalf("sizeof(scene.GlyphInst) = %d, want 8", got)
	}
	if got := unsafe.Sizeof(scene.GlyphMetric{}); got != 32 {
		t.Fatalf("sizeof(scene.GlyphMetric) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(scene.PatchRec{}); got != 96 {
		t.Fatalf("sizeof(scene.PatchRec) = %d, want 96", got)
	}
	if got := unsafe.Sizeof(scene.BrushGPU{}); got != 64 {
		t.Fatalf("sizeof(scene.BrushGPU) = %d, want 64", got)
	}
	if got := unsafe.Sizeof(scene.GradientStopGPU{}); got != 32 {
		t.Fatalf("sizeof(scene.GradientStopGPU) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(scene.CurveSegGPU{}); got != 32 {
		t.Fatalf("sizeof(scene.CurveSegGPU) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(scene.CurveBandGPU{}); got != 8 {
		t.Fatalf("sizeof(scene.CurveBandGPU) = %d, want 8", got)
	}
	if got := unsafe.Sizeof(scene.CurveShapeGPU{}); got != 32 {
		t.Fatalf("sizeof(scene.CurveShapeGPU) = %d, want 32", got)
	}

	var item scene.Item
	if off := unsafe.Offsetof(item.Geom); off != 0 {
		t.Fatalf("offsetof(Item.Geom) = %d, want 0", off)
	}
	if off := unsafe.Offsetof(item.Color0); off != 16 {
		t.Fatalf("offsetof(Item.Color0) = %d, want 16", off)
	}
	if off := unsafe.Offsetof(item.Param); off != 32 {
		t.Fatalf("offsetof(Item.Param) = %d, want 32", off)
	}
	if off := unsafe.Offsetof(item.Kind); off != 48 {
		t.Fatalf("offsetof(Item.Kind) = %d, want 48", off)
	}
	if off := unsafe.Offsetof(item.ClipIdx); off != 52 {
		t.Fatalf("offsetof(Item.ClipIdx) = %d, want 52", off)
	}
	if off := unsafe.Offsetof(item.Extra0); off != 56 {
		t.Fatalf("offsetof(Item.Extra0) = %d, want 56", off)
	}
	if off := unsafe.Offsetof(item.XFFlags); off != 60 {
		t.Fatalf("offsetof(Item.XFFlags) = %d, want 60", off)
	}

	var xform scene.TransformGPU
	if off := unsafe.Offsetof(xform.InvH); off != 48 {
		t.Fatalf("offsetof(TransformGPU.InvH) = %d, want 48", off)
	}
	if off := unsafe.Offsetof(xform.IsPersp); off != 96 {
		t.Fatalf("offsetof(TransformGPU.IsPersp) = %d, want 96", off)
	}

	var clip scene.ClipNode
	if off := unsafe.Offsetof(clip.Rect); off != 0 || unsafe.Offsetof(clip.Radii) != 16 || unsafe.Offsetof(clip.ParentIdx) != 32 || unsafe.Offsetof(clip.XFIdx) != 36 {
		t.Fatalf("unexpected ClipNode offsets: rect=%d radii=%d parent=%d xf=%d",
			unsafe.Offsetof(clip.Rect), unsafe.Offsetof(clip.Radii), unsafe.Offsetof(clip.ParentIdx), unsafe.Offsetof(clip.XFIdx))
	}

	// Internal D3D12 uniform/indirect structs (16B aligned for CBV + 20B ExecuteIndirect args).
	if got := unsafe.Sizeof(frameUniformsGPU{}); got != 64 {
		t.Fatalf("sizeof(frameUniformsGPU) = %d, want 64", got)
	}
	var fu frameUniformsGPU
	if off := unsafe.Offsetof(fu.Reserved0); off != 24 {
		t.Fatalf("offsetof(frameUniformsGPU.Reserved0) = %d, want 24", off)
	}
	if off := unsafe.Offsetof(fu.ChunkCount); off != 28 {
		t.Fatalf("offsetof(frameUniformsGPU.ChunkCount) = %d, want 28", off)
	}
	if off := unsafe.Offsetof(fu.SceneFlags); off != 60 {
		t.Fatalf("offsetof(frameUniformsGPU.SceneFlags) = %d, want 60", off)
	}
	if heapFrameSRVCount != 24 || heapOffXformsRawSRV != 22 || heapOffClipsRawSRV != 23 || heapOffCullCountsUAV != 24 || heapOffIndArgsUAV != 28 || heapOffTexTableStart != 29 || heapOffCountPerSlot != 29+maxTexTableSlots {
		t.Fatalf("unexpected heap offsets: srvCount=%d xformsRaw=%d clipsRaw=%d cullCountsUAV=%d indArgsUAV=%d texTableStart=%d count=%d",
			heapFrameSRVCount, heapOffXformsRawSRV, heapOffClipsRawSRV, heapOffCullCountsUAV, heapOffIndArgsUAV, heapOffTexTableStart, heapOffCountPerSlot)
	}
	if slotStaticEnd != maxInFlight*heapOffCountPerSlot || slotStaticEnd >= shaderVisDescHeapCap {
		t.Fatalf("unexpected slotStaticEnd=%d (maxInFlight=%d perSlot=%d cap=%d)",
			slotStaticEnd, maxInFlight, heapOffCountPerSlot, shaderVisDescHeapCap)
	}
	if maxTrackedAtlasPages < 16 || atlasTexTableSlots != 3*maxTrackedAtlasPages || maxTexTableSlots != atlasTexTableSlots+maxBoundTextures {
		t.Fatalf("unexpected atlas table capacity: pages=%d atlasSlots=%d total=%d", maxTrackedAtlasPages, atlasTexTableSlots, maxTexTableSlots)
	}
	if got := unsafe.Sizeof(spanDescGPU{}); got != 32 {
		t.Fatalf("sizeof(spanDescGPU) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(spanChunkGPU{}); got != 16 {
		t.Fatalf("sizeof(spanChunkGPU) = %d, want 16", got)
	}
	if got := unsafe.Sizeof(texMetaGPU{}); got != 32 {
		t.Fatalf("sizeof(texMetaGPU) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(groupOpUniformsGPU{}); got != 112 {
		t.Fatalf("sizeof(groupOpUniformsGPU) = %d, want 112", got)
	}
	if got := unsafe.Sizeof(clearUniformsGPU{}); got != 48 {
		t.Fatalf("sizeof(clearUniformsGPU) = %d, want 48", got)
	}
	if got := unsafe.Sizeof(blurParamsGPU{}); got != 80 {
		t.Fatalf("sizeof(blurParamsGPU) = %d, want 80", got)
	}
	if got := unsafe.Sizeof(indirectCmdArgsGPU{}); got != 20 {
		t.Fatalf("sizeof(indirectCmdArgsGPU) = %d, want 20", got)
	}
}

func TestEarlyZDepthOrdering(t *testing.T) {
	// Early-Z forward bias: z_A = 1 - (seq + 1.25)/(N + 2), z_B = 1 - (seq + 1.0)/(N + 2).
	// Strict ordering across seq: PassBDepth(seq+1, N) < PassADepth(seq, N) < PassBDepth(seq, N).
	for _, n := range []uint32{1, 16, 256, 4096} {
		for seq := range n {
			zA := scene.PassADepth(seq, n)
			zB := scene.PassBDepth(seq, n)
			wantA := 1.0 - (float32(seq)+1.25)/float32(n+2)
			wantB := 1.0 - (float32(seq)+1.0)/float32(n+2)
			if zA != wantA {
				t.Fatalf("N=%d seq=%d PassADepth=%g, want %g", n, seq, zA, wantA)
			}
			if zB != wantB {
				t.Fatalf("N=%d seq=%d PassBDepth=%g, want %g", n, seq, zB, wantB)
			}
			if !(zA < zB) {
				t.Fatalf("N=%d seq=%d expected zA (%g) < zB (%g)", n, seq, zA, zB)
			}
			if seq+1 < n {
				zBNext := scene.PassBDepth(seq+1, n)
				if !(zBNext < zA) {
					t.Fatalf("N=%d seq=%d expected zB(seq+1)=%g < zA(seq)=%g", n, seq, zBNext, zA)
				}
			}
			if zA <= 0 || zB >= 1 {
				t.Fatalf("N=%d seq=%d depth out of (0,1): zA=%g zB=%g", n, seq, zA, zB)
			}
		}
	}
}

func TestCalConfigDefaults(t *testing.T) {
	t.Setenv("ETCH_D3D12_ROV", "")
	t.Setenv("ETCH_D3D12_SCISSORED_PER_GROUP", "")
	cfg := DefaultCalConfig()
	if cfg.UseROV {
		t.Fatal("UseROV must default to false")
	}
	if cfg.IMRScratchBudgetBytes != gpu.DefaultIMRScratchBudgetBytes {
		t.Fatalf("IMRScratchBudgetBytes = %d, want %d", cfg.IMRScratchBudgetBytes, gpu.DefaultIMRScratchBudgetBytes)
	}
	if cfg.IMRScratchBudgetBytes != 2<<20 {
		t.Fatalf("IMRScratchBudgetBytes = %d, want %d", cfg.IMRScratchBudgetBytes, 2<<20)
	}
	if cfg.PassADepthBiasStep != 0.25 {
		t.Fatalf("PassADepthBiasStep = %v, want 0.25", cfg.PassADepthBiasStep)
	}
	if cfg.PSOBuckets != 1 {
		t.Fatalf("PSOBuckets = %d, want 1", cfg.PSOBuckets)
	}
	if cfg.MaxGlyphsPerRun != scene.MaxGlyphsPerRun {
		t.Fatalf("MaxGlyphsPerRun = %d, want %d", cfg.MaxGlyphsPerRun, scene.MaxGlyphsPerRun)
	}
	if cfg.UseScissoredPerGroup {
		t.Fatal("UseScissoredPerGroup must default to false")
	}

	t.Setenv("ETCH_D3D12_ROV", "1")
	t.Setenv("ETCH_D3D12_SCISSORED_PER_GROUP", "1")
	cfgEnv := DefaultCalConfig()
	if !cfgEnv.UseROV || !cfgEnv.UseScissoredPerGroup {
		t.Fatalf("expected env overrides to enable ROV & ScissoredPerGroup, got %+v", cfgEnv)
	}
}

func TestEmbeddedHLSLCompleteness(t *testing.T) {
	src := EmbeddedHLSL()
	if len(src) == 0 {
		t.Fatal("EmbeddedHLSL is empty")
	}
	required := []string{
		"g_textures[96]",
		"register(t0, space2)",
		"NonUniformResourceIndex",
		"kLinSampler",
		"kNearSampler",
		"apply_blend_21",
		"cs_cull",
		"cs_cull_spans",
		"cs_cull_scatter",
		"CULL_DOMAIN_TARGET_ROI",
		"SCENE_FLAG_DIRTY_EMPTY",
		"cs_roi_blur",
		"eval_prog_frac",
		"progStartFrac",
		"layerBounds",
		"progDir",
		"sigmaScale",
		"g.blendMode == 0u",
		"gm.page != 0u || it.extra0 <= 0.0",
		"3.0 * sigma + 1.0",
		"smoothstep",
		"vs_earlyz",
		"ps_earlyz",
		"vs_unified",
		"ps_unified",
		"ps_backdrop",
		"SV_Target1",
		"FLAG_SUBPIXEL",
		"eval_curve_sample",
		"vs_layer",
		"ps_layer_scratch",
		"ps_blit",
		"vs_clear",
		"ps_clear",
		"vs_custom",
		"CustomOut",
		"TEX_FLAG_NV12",
		"TEX_FLAG_BT601",
		"TEX_FLAG_BT2020",
		"TEX_FLAG_FULL_RANGE",
		"TEX_FLAG_I420",
		"1.25",
		"1.5",
		"1e-3",
		"min(page, 15u)",
		"ATLAS_COLOR_BASE + pIdx",
		"ATLAS_SHAPE_BASE + pIdx",
		"BOUND_TEX_BASE + min(",
	}
	for _, sym := range required {
		if !strings.Contains(src, sym) {
			t.Errorf("shaders.hlsl missing required symbol %q", sym)
		}
	}
	forbidden := []string{
		"ResourceDescriptorHeap",
		"WaveActiveSum",
		"WavePrefixSum",
		"cs_scatter_patch",
		"is_unit_snap_glyph",
		"FLAG_SNAP_TEXT",
		"PatchRec",
		"HEAP_PATCHES",
		"HEAP_ITEMS_UAV",
		"HEAP_BOUNDS_UAV",
		"PATCH_ITEM",
		"PATCH_BOUNDS",
		"PATCH_CLEAR",
		"min(page, 7u)",
		"texTable[24u + min(",
	}
	for _, sym := range forbidden {
		if strings.Contains(src, sym) {
			t.Errorf("shaders.hlsl still contains removed symbol %q", sym)
		}
	}
	// Verify all 21 W3C blend / Porter-Duff modes (0u, 1u..15u, 16u..20u).
	for i := 0; i <= 20; i++ {
		var needle string
		if i < 10 {
			needle = string('0'+byte(i)) + "u"
		} else {
			needle = string('0'+byte(i/10)) + string('0'+byte(i%10)) + "u"
		}
		if i >= 1 && i <= 15 {
			needle = "case " + needle + ":"
		}
		if !strings.Contains(src, needle) {
			t.Errorf("shaders.hlsl apply_blend_21 missing blend mode %q", needle)
		}
	}
}

func TestCustomOutNagaHLSLSemantics(t *testing.T) {
	src := EmbeddedHLSL()
	for _, want := range []string{
		"float2 uv                       : LOC0;",
		"float2 local_px                 : LOC1;",
		"nointerpolation float2 size_px  : LOC2;",
		"nointerpolation float4 color    : LOC3;",
		"nointerpolation float4 u0       : LOC4;",
		"nointerpolation float4 u1       : LOC5;",
		"nointerpolation float4 u2       : LOC6;",
		"nointerpolation float4 radii_px : LOC7;",
		"nointerpolation uint   pflags   : LOC8;",
		"nointerpolation int    clipIdx  : LOC9;",
		"float2 screen_dip               : LOC10;",
		"nointerpolation float  scale    : LOC11;",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("shaders.hlsl CustomOut missing Naga-aligned semantic %q", want)
		}
	}
	// FXC packs VS output registers in declaration order; SV_Position must trail LOC11
	// so LOC0..LOC11 occupy v0..vN matching Naga's FragmentInput__etch_custom_fs.
	if coIdx := strings.Index(src, "struct CustomOut {"); coIdx < 0 {
		t.Fatal("shaders.hlsl missing struct CustomOut")
	} else {
		body := src[coIdx:]
		if end := strings.Index(body, "};"); end > 0 {
			body = body[:end]
		}
		if strings.Index(body, "SV_Position") < strings.Index(body, "LOC11") {
			t.Errorf("CustomOut SV_Position must come after LOC11 for FXC register-packing parity with Naga PS")
		}
	}
}
