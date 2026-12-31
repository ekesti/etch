package gpu

import (
	"context"
	"log/slog"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/capwarn"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/logging"
)

func typeHasPointers(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Pointer, reflect.UnsafePointer, reflect.Slice, reflect.Map, reflect.Chan, reflect.Func, reflect.Interface, reflect.String:
		return true
	case reflect.Array:
		return typeHasPointers(t.Elem())
	case reflect.Struct:
		for i := range t.NumField() {
			if typeHasPointers(t.Field(i).Type) {
				return true
			}
		}
	}
	return false
}

func TestRDGPointerFreePODAndBackendCaps(t *testing.T) {
	t.Parallel()
	if typeHasPointers(reflect.TypeOf(RDGTargetDesc{})) {
		t.Fatal("RDGTargetDesc must be pointer-free")
	}
	if typeHasPointers(reflect.TypeOf(RDGPass{})) {
		t.Fatal("RDGPass must be pointer-free")
	}
	if got := BackendD3D12.String(); got != "d3d12" {
		t.Fatalf("BackendD3D12.String() = %q, want %q", got, "d3d12")
	}
}

func TestRDGTBDRMemorylessDepth4AndSpill(t *testing.T) {
	t.Parallel()
	sc := &scene.GPUScene{Scale: 1, LayoutWidth: 1280, LayoutHeight: 720}
	for i := range 5 {
		sc.LayerOps = append(sc.LayerOps, scene.LayerOp{
			Kind:   scene.LayerOpPush,
			Blend:  scene.BlendMode(i % int(scene.BlendPlusLighter+1)),
			Bounds: geom.RectF{X: 10, Y: 10, W: 200, H: 100},
		})
	}
	for range 5 {
		sc.LayerOps = append(sc.LayerOps, scene.LayerOp{Kind: scene.LayerOpPop})
	}

	caps := Caps{
		Backend:            BackendMetal,
		UnifiedMemory:      true,
		MaxMemorylessDepth: DefaultMaxMemorylessDepth,
	}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(sc, caps, scene.CullCPU, geom.RectF{W: 1280, H: 720}, &plan)

	if plan.Mode != RDGLowerTBDRMemoryless {
		t.Fatalf("Mode = %v, want RDGLowerTBDRMemoryless", plan.Mode)
	}
	if len(plan.Targets) != 5 {
		t.Fatalf("len(Targets) = %d, want 5", len(plan.Targets))
	}
	for i := range 4 {
		if !plan.Targets[i].Memoryless {
			t.Fatalf("target %d expected Memoryless=true within depth 4", i)
		}
	}
	if plan.Targets[4].Memoryless {
		t.Fatal("depth 5 target must spill out of Memoryless")
	}
	if plan.ScratchBytesUsed == 0 {
		t.Fatal("expected spilled depth 5 target to account ScratchBytesUsed > 0")
	}
	var sawSpill bool
	for _, p := range plan.Passes {
		if p.UseLocalRead {
			t.Fatal("Metal TBDR should not set Vulkan UseLocalRead=true")
		}
		if p.Kind == RDGPassScratchGroup && p.TargetIdx == 4 && p.SampleNearest {
			sawSpill = true
		}
	}
	if !sawSpill {
		t.Fatal("expected spilled depth 5 RDGPassScratchGroup with SampleNearest=true")
	}
}

func TestRDGCoalescedEffectPadScratchGroups(t *testing.T) {
	t.Parallel()
	sc := &scene.GPUScene{Scale: 1, LayoutWidth: 2560, LayoutHeight: 1600}
	sc.Spans = append(sc.Spans, scene.SpanDesc{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1})
	for g := range 4 {
		x := float64(100 + g*480)
		sp := uint32(len(sc.Spans))
		sc.LayerOps = append(sc.LayerOps,
			scene.LayerOp{Kind: scene.LayerOpPush, SpanIdx: sp, EffectPad: 8, Opacity: 1, Bounds: geom.RectF{X: x, Y: 200, W: 380, H: 240}},
			scene.LayerOp{Kind: scene.LayerOpPop, SpanIdx: sp + 1, EffectPad: 8, Opacity: 1, Bounds: geom.RectF{X: x, Y: 200, W: 380, H: 240}},
		)
		sc.Spans = append(sc.Spans, scene.SpanDesc{FirstItem: uint32(1 + g), ItemCount: 1})
	}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(sc, Caps{Backend: BackendMetal, UnifiedMemory: true, MaxMemorylessDepth: DefaultMaxMemorylessDepth}, scene.CullCPU, geom.RectF{W: 2560, H: 1600}, &plan)
	want := []RDGPassKind{RDGPassMainRender, RDGPassMainRender, RDGPassMainRender, RDGPassMainRender, RDGPassMainRender, RDGPassScratchGroup, RDGPassScratchGroup, RDGPassScratchGroup, RDGPassScratchGroup}
	if len(plan.Passes) != len(want) {
		t.Fatalf("len(Passes)=%d, want %d", len(plan.Passes), len(want))
	}
	for i, wk := range want {
		if plan.Passes[i].Kind != wk {
			t.Fatalf("pass[%d].Kind=%v, want %v", i, plan.Passes[i].Kind, wk)
		}
	}
}

func TestRDGVulkanTBDRLocalReadAndAllBlendsMasks(t *testing.T) {
	t.Parallel()
	sc := &scene.GPUScene{Scale: 1, LayoutWidth: 1080, LayoutHeight: 2400}
	sc.LayerOps = append(sc.LayerOps,
		scene.LayerOp{Kind: scene.LayerOpPush, Blend: scene.BlendHue, Bounds: geom.RectF{X: 0, Y: 0, W: 300, H: 200}},
		scene.LayerOp{Kind: scene.LayerOpMaskBegin, Mask: scene.MaskInvertedAlpha, Bounds: geom.RectF{X: 0, Y: 0, W: 300, H: 200}},
		scene.LayerOp{Kind: scene.LayerOpMaskEnd},
		scene.LayerOp{Kind: scene.LayerOpPop},
	)
	caps := Caps{
		Backend:            BackendVulkan,
		HasLazilyAllocated: true,
		MaxMemorylessDepth: 4,
	}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(sc, caps, scene.CullGPU, geom.RectF{W: 1080, H: 2400}, &plan)

	if plan.Mode != RDGLowerTBDRMemoryless {
		t.Fatalf("Mode = %v, want RDGLowerTBDRMemoryless", plan.Mode)
	}
	if len(plan.Passes) == 0 || plan.Passes[0].Kind != RDGPassGPUCull {
		t.Fatalf("expected leading RDGPassGPUCull pass, got %+v", plan.Passes)
	}
	var sawLocal, sawMask, sawHue bool
	for _, p := range plan.Passes {
		if p.UseLocalRead {
			sawLocal = true
		}
		if p.Mask == scene.MaskInvertedAlpha && p.SecondaryTargetIdx >= 0 {
			sawMask = true
		}
		if p.Kind == RDGPassLayerPop && p.Blend == scene.BlendHue {
			sawHue = true
		}
	}
	if !sawLocal || !sawMask || !sawHue {
		t.Fatalf("missing flags on Vulkan TBDR: local=%v mask=%v hue=%v", sawLocal, sawMask, sawHue)
	}
}

func TestRDGIMRL2ScratchBudgetAndOverflowScissored(t *testing.T) {
	t.Parallel()
	sc := &scene.GPUScene{
		Scale:        1,
		LayoutWidth:  2560,
		LayoutHeight: 1600,
		Patches:      make([]scene.PatchRec, 1),
	}
	// 4 x (400x256x4 = 409,600 B) = 1,638,400 B <= 2 MiB; 5th (800x512x4 = 1,638,400 B) overflows.
	for i := range 4 {
		sc.LayerOps = append(sc.LayerOps,
			scene.LayerOp{Kind: scene.LayerOpPush, Blend: scene.BlendMultiply, Bounds: geom.RectF{X: float64(i * 50), Y: 20, W: 400, H: 256}},
			scene.LayerOp{Kind: scene.LayerOpPop},
		)
	}
	sc.LayerOps = append(sc.LayerOps,
		scene.LayerOp{Kind: scene.LayerOpPush, Blend: scene.BlendScreen, Bounds: geom.RectF{X: 10, Y: 300, W: 800, H: 512}},
		scene.LayerOp{Kind: scene.LayerOpPop},
	)

	caps := Caps{
		Backend:               BackendVulkan,
		HasLazilyAllocated:    false,
		MaxMemorylessDepth:    0,
		IMRScratchBudgetBytes: DefaultIMRScratchBudgetBytes,
	}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(sc, caps, scene.CullCPU, geom.RectF{W: 2560, H: 1600}, &plan)

	if plan.Mode != RDGLowerIMRL2Scratch {
		t.Fatalf("Mode = %v, want RDGLowerIMRL2Scratch", plan.Mode)
	}
	if plan.ScratchBytesUsed != 4*400*256*4 || plan.ScratchBytesUsed > DefaultIMRScratchBudgetBytes {
		t.Fatalf("ScratchBytesUsed = %d, want %d <= %d", plan.ScratchBytesUsed, 4*400*256*4, DefaultIMRScratchBudgetBytes)
	}
	var scratchCount, scissoredCount int
	for _, p := range plan.Passes {
		if p.UseLocalRead {
			t.Fatal("UseLocalRead must NEVER be true on desktop IMR")
		}
		if p.Kind == RDGPassScratchGroup {
			if !p.SampleNearest {
				t.Fatal("IMR ScratchRT pass must set SampleNearest=true")
			}
			scratchCount++
			if p.UseScissoredPerGroup {
				scissoredCount++
			}
		}
	}
	if scratchCount != 5 || scissoredCount != 1 {
		t.Fatalf("scratchCount=%d scissoredCount=%d, want 5 and 1", scratchCount, scissoredCount)
	}
}

func TestRDGComputeROIBlurAndExportInvariants(t *testing.T) {
	t.Parallel()
	sc := &scene.GPUScene{Scale: 2, LayoutWidth: 1280, LayoutHeight: 720}
	sc.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpEffect, EffectPad: 8, BlurRadius: 12, Bounds: geom.RectF{X: 100, Y: 100, W: 200, H: 100}},
		{Kind: scene.LayerOpBackdrop, EffectPad: 6, BlurRadius: 18, Bounds: geom.RectF{X: 2, Y: 2, W: 50, H: 50}},
		{Kind: scene.LayerOpExport, ExportID: 77, Bounds: geom.RectF{X: 10, Y: 20, W: 300, H: 150}},
	}
	caps := Caps{Backend: BackendD3D12, SupportsComputeROIBlur: true, SubtreeExport: true}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(sc, caps, scene.CullCPU, geom.RectF{W: 1280, H: 720}, &plan)

	if len(plan.Targets) != 3 {
		t.Fatalf("len(Targets) = %d, want 3", len(plan.Targets))
	}
	// Effect 0: expanded [92, 92, 216, 116] @ 2x -> 432x232 RGBA8Unorm.
	t0 := plan.Targets[0]
	if t0.Format != RDGFormatRGBA8Unorm || t0.Width != 432 || t0.Height != 232 || t0.Memoryless {
		t.Fatalf("unexpected effect target: %+v", t0)
	}
	p0 := plan.Passes[0]
	if p0.Kind != RDGPassComputeROIBlur || p0.CopyROI != (geom.RectF{X: 92, Y: 92, W: 216, H: 116}) || p0.EffectPad != 8 {
		t.Fatalf("unexpected effect pass: %+v", p0)
	}
	// Backdrop 1: clamped to viewport origin [0, 0, 58, 58].
	p1 := plan.Passes[1]
	if p1.Kind != RDGPassComputeROIBlur || p1.CopyROI != (geom.RectF{X: 0, Y: 0, W: 58, H: 58}) {
		t.Fatalf("unexpected clamped backdrop ROI: %+v", p1.CopyROI)
	}
	// Export 2: Persistent && Exportable && !Memoryless && EmitExportBarrier.
	t2 := plan.Targets[2]
	if !t2.Persistent || !t2.Exportable || t2.Memoryless || t2.ExportID != 77 {
		t.Fatalf("export target invariant violated: %+v", t2)
	}
	p2 := plan.Passes[2]
	if p2.Kind != RDGPassExport || !p2.EmitExportBarrier || p2.TargetIdx != 2 {
		t.Fatalf("export pass invariant violated: %+v", p2)
	}
}

func TestRDGProgressiveBackdropBlurFields(t *testing.T) {
	t.Parallel()
	bounds := geom.RectF{X: 20, Y: 40, W: 200, H: 80}
	sc := &scene.GPUScene{Scale: 2, LayoutWidth: 1280, LayoutHeight: 720}
	sc.LayerOps = []scene.LayerOp{
		{
			Kind:          scene.LayerOpBackdrop,
			EffectPad:     12,
			BlurRadius:    16,
			ProgDir:       [2]float32{0, -1},
			ProgStartFrac: 0.25,
			Bounds:        bounds,
		},
		{
			Kind:          scene.LayerOpExport,
			ExportID:      9,
			ProgDir:       [2]float32{0, 1},
			ProgStartFrac: 0.5,
			Bounds:        bounds,
		},
	}
	caps := Caps{Backend: BackendMetal, UnifiedMemory: true, SupportsComputeROIBlur: true, SubtreeExport: true}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(sc, caps, scene.CullCPU, geom.RectF{W: 1280, H: 720}, &plan)

	if len(plan.Passes) < 2 {
		t.Fatalf("len(Passes) = %d, want >= 2", len(plan.Passes))
	}
	p0 := plan.Passes[0]
	if p0.Kind != RDGPassComputeROIBlur {
		t.Fatalf("pass[0].Kind = %v, want RDGPassComputeROIBlur", p0.Kind)
	}
	if p0.ProgDir != ([2]float32{0, -1}) || p0.ProgStartFrac != 0.25 {
		t.Fatalf("pass[0] progressive params = (%v, %v), want ([0 -1], 0.25)", p0.ProgDir, p0.ProgStartFrac)
	}
	if p0.LayerBounds != bounds {
		t.Fatalf("pass[0].LayerBounds = %+v, want unpadded %+v", p0.LayerBounds, bounds)
	}
	wantROI := geom.RectF{X: 8, Y: 28, W: 224, H: 104}
	if p0.CopyROI != wantROI {
		t.Fatalf("pass[0].CopyROI = %+v, want padded %+v", p0.CopyROI, wantROI)
	}
	p1 := plan.Passes[1]
	if p1.Kind != RDGPassExport || p1.ProgDir != ([2]float32{}) || p1.ProgStartFrac != 0 {
		t.Fatalf("export pass should not carry progressive blur params: %+v", p1)
	}
}

func makeBenchRDGScene() *scene.GPUScene {
	sc := &scene.GPUScene{
		Scale:        2,
		LayoutWidth:  2560,
		LayoutHeight: 1600,
		Patches:      make([]scene.PatchRec, 4),
		Spans:        make([]scene.SpanDesc, 6),
	}
	sc.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpPush, SpanIdx: 1, Blend: scene.BlendMultiply, Bounds: geom.RectF{X: 40, Y: 40, W: 300, H: 200}},
		{Kind: scene.LayerOpMaskBegin, SpanIdx: 2, Mask: scene.MaskAlpha, Bounds: geom.RectF{X: 40, Y: 40, W: 300, H: 200}},
		{Kind: scene.LayerOpMaskEnd, SpanIdx: 3},
		{Kind: scene.LayerOpPop, SpanIdx: 4},
		{Kind: scene.LayerOpBackdrop, SpanIdx: 4, EffectPad: 8, BlurRadius: 16, Bounds: geom.RectF{X: 400, Y: 100, W: 240, H: 120}},
		{Kind: scene.LayerOpExport, SpanIdx: 5, ExportID: 3, Bounds: geom.RectF{X: 20, Y: 20, W: 128, H: 128}},
	}
	return sc
}

func TestRDGCompileZeroAllocs(t *testing.T) {
	sc := makeBenchRDGScene()
	caps := Caps{Backend: BackendVulkan, IMRScratchBudgetBytes: DefaultIMRScratchBudgetBytes, SupportsComputeROIBlur: true}
	vp := geom.RectF{W: 2560, H: 1600}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(sc, caps, scene.CullGPU, vp, &plan)

	allocs := testing.AllocsPerRun(50, func() {
		c.Compile(sc, caps, scene.CullGPU, vp, &plan)
	})
	if allocs != 0 {
		t.Fatalf("warm RDGCompiler.Compile allocated %.1f times/run (want 0)", allocs)
	}
}

func BenchmarkRDGCompile(b *testing.B) {
	sc := makeBenchRDGScene()
	caps := Caps{Backend: BackendVulkan, IMRScratchBudgetBytes: DefaultIMRScratchBudgetBytes, SupportsComputeROIBlur: true}
	vp := geom.RectF{W: 2560, H: 1600}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(sc, caps, scene.CullGPU, vp, &plan)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Compile(sc, caps, scene.CullGPU, vp, &plan)
	}
}

func TestRDGClampAndPixelsSnapsToPhysicalPixelGrid(t *testing.T) {
	vp := geom.RectF{W: 1216, H: 897.6}
	cases := []struct {
		name  string
		in    geom.RectF
		scale float32
	}{
		{"125pct_fractional", geom.RectF{X: 437.9626, Y: 356.6102, W: 340.0748, H: 368.0810}, 1.25},
		{"120pct_non_dyadic", geom.RectF{X: 100.3, Y: 200.7, W: 333.1, H: 250.4}, 1.2},
		{"150pct_fractional", geom.RectF{X: 12.1, Y: 34.9, W: 101.2, H: 88.3}, 1.5},
		{"200pct_clamped", geom.RectF{X: -4.2, Y: 890.1, W: 50.3, H: 20.0}, 2.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			roi, w, h := clampAndPixels(tc.in, vp, tc.scale)
			s := float64(tc.scale)
			if math.Abs(roi.X*s-math.Round(roi.X*s)) > 1e-4 {
				t.Fatalf("roi.X*scale = %.6f not snapped to integer pixel", roi.X*s)
			}
			if math.Abs(roi.Y*s-math.Round(roi.Y*s)) > 1e-4 {
				t.Fatalf("roi.Y*scale = %.6f not snapped to integer pixel", roi.Y*s)
			}
			if math.Abs(roi.W*s-float64(w)) > 1e-4 || math.Abs(roi.H*s-float64(h)) > 1e-4 {
				t.Fatalf("roi size in px (%.6f, %.6f) != (%d, %d)", roi.W*s, roi.H*s, w, h)
			}
			// Snapped ROI must enclose the clamped input rect.
			cx0, cy0 := max(tc.in.X, vp.X), max(tc.in.Y, vp.Y)
			cx1, cy1 := min(tc.in.X+tc.in.W, vp.X+vp.W), min(tc.in.Y+tc.in.H, vp.Y+vp.H)
			if roi.X > cx0+1e-4 || roi.Y > cy0+1e-4 || roi.X+roi.W < cx1-1e-4 || roi.Y+roi.H < cy1-1e-4 {
				t.Fatalf("snapped roi %+v does not enclose clamped input [%v..%v, %v..%v]", roi, cx0, cx1, cy0, cy1)
			}
		})
	}
}

func TestRDGElidesNoOpOpacityOneLayerPush(t *testing.T) {
	t.Parallel()
	tbdrCaps := Caps{Backend: BackendMetal, UnifiedMemory: true, MaxMemorylessDepth: DefaultMaxMemorylessDepth}
	imrCaps := Caps{Backend: BackendVulkan, IMRScratchBudgetBytes: DefaultIMRScratchBudgetBytes}
	vp := geom.RectF{W: 800, H: 600}

	// 1. Idle opacity-1.0 LayerOpPush/Pop elides cleanly on both TBDR and IMR (0 targets, 1 merged MainRender).
	scIdle := &scene.GPUScene{
		Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
			{FirstItem: 1, ItemCount: 2, LayerOpIdx: 0},
			{FirstItem: 3, ItemCount: 1, LayerOpIdx: -1},
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 1.0, Blend: scene.BlendNormal, Bounds: geom.RectF{X: 10, Y: 10, W: 100, H: 40}},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
		},
	}
	for _, tc := range []struct {
		name string
		caps Caps
	}{{"tbdr", tbdrCaps}, {"imr", imrCaps}} {
		var c RDGCompiler
		var plan RDGPlan
		c.Compile(scIdle, tc.caps, scene.CullCPU, vp, &plan)
		if len(plan.Targets) != 0 {
			t.Fatalf("%s: expected 0 targets for elided opacity-1.0 LayerOpPush, got %d", tc.name, len(plan.Targets))
		}
		if len(plan.Passes) != 1 || plan.Passes[0].Kind != RDGPassMainRender || plan.Passes[0].SpanStart != 0 || plan.Passes[0].SpanCount != 3 {
			t.Fatalf("%s: expected single merged MainRender(0..3), got %+v", tc.name, plan.Passes)
		}
	}

	// 2. Opacity-1.0 LayerOpPush wrapping LayerOpMaskBegin MUST NOT be elided.
	scMask := &scene.GPUScene{
		Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, LayerOpIdx: 0},
			{FirstItem: 1, ItemCount: 1, LayerOpIdx: 1},
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1.0, Blend: scene.BlendNormal, Bounds: geom.RectF{W: 100, H: 100}},
			{Kind: scene.LayerOpMaskBegin, SpanIdx: 0, Mask: scene.MaskAlpha, Opacity: 1.0, Bounds: geom.RectF{W: 100, H: 100}},
			{Kind: scene.LayerOpMaskEnd, SpanIdx: 1},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
		},
	}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(scMask, tbdrCaps, scene.CullCPU, vp, &plan)
	if len(plan.Targets) != 2 {
		t.Fatalf("masked opacity-1.0 LayerOpPush was wrongly elided: len(Targets)=%d, want 2", len(plan.Targets))
	}

	// 3. Opacity-1.0 LayerOpPush with Blend, ColorFilter, Blur, or Opacity < 1 MUST NOT be elided.
	nonElidable := []struct {
		name string
		op   scene.LayerOp
	}{
		{"blend", scene.LayerOp{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 1.0, Blend: scene.BlendMultiply, Bounds: geom.RectF{W: 64, H: 64}}},
		{"colorFilter", scene.LayerOp{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 1.0, ColorFilter: [4]float32{1, 0, 0, 1}, Bounds: geom.RectF{W: 64, H: 64}}},
		{"blur", scene.LayerOp{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 1.0, BlurRadius: 4, EffectPad: 12, Bounds: geom.RectF{W: 64, H: 64}}},
		{"partialOpacity", scene.LayerOp{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.8, Bounds: geom.RectF{W: 64, H: 64}}},
	}
	for _, tc := range nonElidable {
		sc := &scene.GPUScene{
			Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
			Spans:    []scene.SpanDesc{{FirstItem: 0, ItemCount: 1}, {FirstItem: 1, ItemCount: 1}},
			LayerOps: []scene.LayerOp{tc.op, {Kind: scene.LayerOpPop, SpanIdx: 2}},
		}
		c.Compile(sc, tbdrCaps, scene.CullCPU, vp, &plan)
		if len(plan.Targets) == 0 {
			t.Fatalf("%s: non-noop LayerOpPush was wrongly elided", tc.name)
		}
	}

	// 4. Nested idle LayerOpPush inside real Opacity:0.5 layer elides inner only (1 target total).
	scNested := &scene.GPUScene{
		Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1},
			{FirstItem: 1, ItemCount: 1},
			{FirstItem: 2, ItemCount: 1},
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 0.5, Bounds: geom.RectF{W: 200, H: 100}},
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 1.0, Bounds: geom.RectF{W: 100, H: 50}},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
			{Kind: scene.LayerOpPop, SpanIdx: 3},
		},
	}
	c.Compile(scNested, tbdrCaps, scene.CullCPU, vp, &plan)
	if len(plan.Targets) != 1 {
		t.Fatalf("nested idle inside active layer: len(Targets)=%d, want 1", len(plan.Targets))
	}
}

func TestRDGNestedOpacityInsideOffscreenOrCachedLayerIsNotMemoryless(t *testing.T) {
	var c RDGCompiler
	var plan RDGPlan
	vp := geom.RectF{W: 400, H: 300}
	tbdrCaps := Caps{Backend: BackendMetal, UnifiedMemory: true, MaxMemorylessDepth: 4}

	// Outer cached layer (partially offscreen on the left at X=-20) with a nested
	// Opacity:0.7 child whose bounds extend into the offscreen region of the card.
	sc := &scene.GPUScene{
		Scale: 2, LayoutWidth: 400, LayoutHeight: 300,
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1},
			{FirstItem: 1, ItemCount: 1},
			{FirstItem: 2, ItemCount: 1},
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1.0, CacheKey: 99, CacheGen: 1, Bounds: geom.RectF{X: -20, Y: 10, W: 140, H: 80}},
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.7, Bounds: geom.RectF{X: -12, Y: 60, W: 60, H: 16}},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
			{Kind: scene.LayerOpPop, SpanIdx: 3},
		},
	}
	c.Compile(sc, tbdrCaps, scene.CullCPU, vp, &plan)
	if len(plan.Targets) != 2 {
		t.Fatalf("len(Targets) = %d, want 2", len(plan.Targets))
	}
	outerT, innerT := plan.Targets[0], plan.Targets[1]
	if outerT.Memoryless || outerT.CacheKey != 99 {
		t.Fatalf("outer target = %+v, want non-memoryless CacheKey=99", outerT)
	}
	if innerT.Memoryless {
		t.Fatalf("inner Opacity:0.7 target inside cached layer must not be Memoryless: %+v", innerT)
	}
	if innerT.ParentTargetIdx != 0 {
		t.Fatalf("inner ParentTargetIdx = %d, want 0", innerT.ParentTargetIdx)
	}
	// Inner child inside partially-offscreen cached card must clamp to cached card ROI
	// rather than viewport X=0 so X=-12..48 stays intact (60 DIPs = 120 px at 2x).
	if innerT.Width < 120 {
		t.Fatalf("inner target width = %d px, want >= 120 px (must not clip to viewport X=0 inside cached parent)", innerT.Width)
	}
	var sawInnerRender, sawInnerPop, sawOuterPop bool
	for _, p := range plan.Passes {
		if p.Kind == RDGPassLayerPush || p.Kind == RDGPassLayerPop {
			t.Fatalf("unexpected TBDR memoryless pass %+v inside non-memoryless cached parent", p)
		}
		if p.Kind == RDGPassMainRender && p.TargetIdx == 1 {
			sawInnerRender = true
			if !p.UseScissoredPerGroup {
				t.Fatalf("inner MainRender must mark UseScissoredPerGroup=true: %+v", p)
			}
		}
		if p.Kind == RDGPassScratchGroup && p.TargetIdx == 1 {
			sawInnerPop = true
			if p.DstTargetIdx != 0 || !p.UseScissoredPerGroup {
				t.Fatalf("inner ScratchGroup pop = %+v, want DstTargetIdx=0 UseScissoredPerGroup=true", p)
			}
		}
		if p.Kind == RDGPassScratchGroup && p.TargetIdx == 0 {
			sawOuterPop = true
			if p.DstTargetIdx != -1 {
				t.Fatalf("outer ScratchGroup pop DstTargetIdx = %d, want -1", p.DstTargetIdx)
			}
		}
	}
	if !sawInnerRender || !sawInnerPop || !sawOuterPop {
		t.Fatalf("missing passes: innerRender=%v innerPop=%v outerPop=%v", sawInnerRender, sawInnerPop, sawOuterPop)
	}

	// Same invariant when outer layer is non-memoryless due to blur (EffectPad > 0).
	scBlur := &scene.GPUScene{
		Scale: 1, LayoutWidth: 400, LayoutHeight: 300,
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1},
			{FirstItem: 1, ItemCount: 1},
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1.0, BlurRadius: 4, EffectPad: 12, Bounds: geom.RectF{X: 20, Y: 20, W: 120, H: 80}},
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.7, Bounds: geom.RectF{X: 30, Y: 40, W: 60, H: 20}},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
		},
	}
	c.Compile(scBlur, tbdrCaps, scene.CullCPU, vp, &plan)
	if len(plan.Targets) < 2 || plan.Targets[1].Memoryless {
		t.Fatalf("nested opacity inside blurred offscreen layer must not be Memoryless: %+v", plan.Targets)
	}
}

func TestRDGStandaloneEffectAndStrictMaskEndMatching(t *testing.T) {
	t.Parallel()
	vp := geom.RectF{W: 800, H: 600}
	imrCaps := Caps{Backend: BackendD3D12, SupportsComputeROIBlur: true, IMRScratchBudgetBytes: DefaultIMRScratchBudgetBytes}

	// 1. Mixed nested standalone LayerOpEffect + paired LayerOpEffect inside LayerOpPush...Pop.
	sc := &scene.GPUScene{
		Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
		Spans: make([]scene.SpanDesc, 5),
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 0.9, Bounds: geom.RectF{X: 10, Y: 10, W: 300, H: 200}},
			{Kind: scene.LayerOpEffect, Flags: scene.LayerOpFlagStandalone, SpanIdx: 1, BlurRadius: 6, Bounds: geom.RectF{X: 20, Y: 20, W: 80, H: 60}},
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.7, Bounds: geom.RectF{X: 30, Y: 30, W: 160, H: 120}},
			{Kind: scene.LayerOpEffect, SpanIdx: 2, BlurRadius: 4, EffectPad: 12, Bounds: geom.RectF{X: 40, Y: 40, W: 80, H: 60}},
			{Kind: scene.LayerOpPop, SpanIdx: 3},
			{Kind: scene.LayerOpPop, SpanIdx: 4},
			{Kind: scene.LayerOpPop, SpanIdx: 5},
		},
	}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(sc, imrCaps, scene.CullCPU, vp, &plan)

	// Targets: Push0(ScratchAtlas), StandaloneEffect1(BlurOutput), Push2(PerGroup), PairedEffect3(PerGroup), PairedEffect3Blur(BlurOutput).
	if len(plan.Targets) != 5 {
		t.Fatalf("len(Targets) = %d, want 5: %+v", len(plan.Targets), plan.Targets)
	}
	if plan.Targets[0].Storage != RDGStorageScratchAtlas || !plan.Targets[0].HasDraws {
		t.Fatalf("Push0 target unexpected: %+v", plan.Targets[0])
	}
	if plan.Targets[1].Storage != RDGStorageBlurOutput || plan.Targets[1].ParentTargetIdx != 0 {
		t.Fatalf("StandaloneEffect1 target unexpected: %+v", plan.Targets[1])
	}
	if plan.Targets[2].Storage != RDGStoragePerGroup || plan.Targets[2].ParentTargetIdx != 0 {
		t.Fatalf("Push2 target unexpected: %+v", plan.Targets[2])
	}
	if plan.Targets[3].Storage != RDGStoragePerGroup || plan.Targets[3].ParentTargetIdx != 2 {
		t.Fatalf("PairedEffect3 target unexpected: %+v", plan.Targets[3])
	}
	if plan.Targets[4].Storage != RDGStorageBlurOutput || plan.Targets[4].ParentTargetIdx != 2 {
		t.Fatalf("PairedEffect3Blur target unexpected: %+v", plan.Targets[4])
	}
	// StandaloneEffect1 had EffectPad==0, BlurRadius==6 -> ceil(6*3)=18 pad fallback.
	if want := (geom.RectF{X: 2, Y: 2, W: 116, H: 96}); plan.Targets[1].ROI != want {
		t.Fatalf("StandaloneEffect1 padded ROI = %+v, want %+v", plan.Targets[1].ROI, want)
	}

	// 2. Strict MaskEnd <-> MaskBegin matching: stray MaskEnd must not close Push.
	scStray := &scene.GPUScene{
		Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
		Spans: make([]scene.SpanDesc, 2),
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 0.5, Bounds: geom.RectF{X: 10, Y: 10, W: 100, H: 80}},
			{Kind: scene.LayerOpMaskEnd, SpanIdx: 1},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
		},
	}
	c.Compile(scStray, imrCaps, scene.CullCPU, vp, &plan)
	if len(plan.Targets) != 1 || !plan.Targets[0].HasDraws {
		t.Fatalf("stray MaskEnd broke Push/Pop pairing: targets=%+v", plan.Targets)
	}
	pops := 0
	for _, p := range plan.Passes {
		if p.Kind == RDGPassScratchGroup && p.TargetIdx == 0 {
			pops++
		}
	}
	if pops != 1 {
		t.Fatalf("expected exactly 1 ScratchGroup pop for Push, got %d", pops)
	}

	// 3. Non-memoryless LayerOpMaskBegin aligns (ROI, Width, Height) 1:1 to its enclosing blurred parent.
	scMask := &scene.GPUScene{
		Scale: 2, LayoutWidth: 800, LayoutHeight: 600,
		Spans: make([]scene.SpanDesc, 2),
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1.0, BlurRadius: 5, Bounds: geom.RectF{X: 50, Y: 60, W: 100, H: 80}},
			{Kind: scene.LayerOpMaskBegin, SpanIdx: 0, Mask: scene.MaskAlpha, Bounds: geom.RectF{X: 60, Y: 70, W: 40, H: 30}},
			{Kind: scene.LayerOpMaskEnd, SpanIdx: 1},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
		},
	}
	c.Compile(scMask, imrCaps, scene.CullCPU, vp, &plan)
	if len(plan.Targets) < 2 {
		t.Fatalf("expected >= 2 targets for blurred masked layer, got %d", len(plan.Targets))
	}
	parentT, maskT := plan.Targets[0], plan.Targets[1]
	if maskT.Storage != RDGStoragePerGroup {
		t.Fatalf("offscreen mask storage = %v, want RDGStoragePerGroup", maskT.Storage)
	}
	if maskT.Width != parentT.Width || maskT.Height != parentT.Height || maskT.ROI != parentT.ROI {
		t.Fatalf("offscreen mask (%dx%d %+v) not aligned to blurred parent (%dx%d %+v)",
			maskT.Width, maskT.Height, maskT.ROI, parentT.Width, parentT.Height, parentT.ROI)
	}
}

func TestRDGBackdropPadFallbackEmptyTargetsAndMainNeedsDepthPreserve(t *testing.T) {
	t.Parallel()
	vp := geom.RectF{W: 800, H: 600}
	imrCaps := Caps{Backend: BackendD3D12, SupportsComputeROIBlur: true, SubtreeExport: true, IMRScratchBudgetBytes: DefaultIMRScratchBudgetBytes}
	var c RDGCompiler
	var plan RDGPlan

	// 1. LayerOpBackdrop with EffectPad==0 applies ceil(BlurRadius*3) fallback.
	scBackdrop := &scene.GPUScene{
		Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
		Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1}},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpBackdrop, SpanIdx: 0, EffectPad: 0, BlurRadius: 10, Bounds: geom.RectF{X: 50, Y: 50, W: 100, H: 80}},
		},
	}
	c.Compile(scBackdrop, imrCaps, scene.CullCPU, vp, &plan)
	if len(plan.Targets) != 1 || plan.Targets[0].Storage != RDGStorageBlurOutput {
		t.Fatalf("unexpected backdrop targets: %+v", plan.Targets)
	}
	if want := (geom.RectF{X: 20, Y: 20, W: 160, H: 140}); plan.Passes[0].CopyROI != want {
		t.Fatalf("backdrop EffectPad==0 fallback CopyROI = %+v, want %+v", plan.Passes[0].CopyROI, want)
	}
	// Pass 0 main-reading ComputeROIBlur followed by MainRender(main) MUST preserve depth (D3D12-04)!
	if !plan.MainNeedsDepthPreserve {
		t.Fatal("expected MainNeedsDepthPreserve=true when Pass 0 main-reading ComputeROIBlur precedes MainRender(main)")
	}

	// 2. Single-pass scenes, offscreen blurs before single main pass, and ExportOnly before single main pass MUST keep DISCARD (false).
	singlePassCases := []struct {
		name string
		sc   *scene.GPUScene
	}{
		{
			name: "plain_single_main",
			sc:   &scene.GPUScene{Scale: 1, LayoutWidth: 800, LayoutHeight: 600, Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1}}},
		},
		{
			name: "hoisted_scratch_and_normal_pop",
			sc: &scene.GPUScene{
				Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
				Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1}, {FirstItem: 1, ItemCount: 1}},
				LayerOps: []scene.LayerOp{
					{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.5, Bounds: geom.RectF{X: 10, Y: 10, W: 80, H: 60}},
					{Kind: scene.LayerOpPop, SpanIdx: 2},
				},
			},
		},
		{
			name: "offscreen_blur_before_single_main",
			sc: &scene.GPUScene{
				Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
				Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1}, {FirstItem: 1, ItemCount: 1}},
				LayerOps: []scene.LayerOp{
					{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 0.8, BlurRadius: 4, Bounds: geom.RectF{X: 10, Y: 10, W: 80, H: 60}},
					{Kind: scene.LayerOpPop, SpanIdx: 1},
				},
			},
		},
		{
			name: "export_only_before_single_main",
			sc: &scene.GPUScene{
				Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
				Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1}, {FirstItem: 1, ItemCount: 1}},
				LayerOps: []scene.LayerOp{
					{Kind: scene.LayerOpExport, SpanIdx: 0, SpanCount: 1, ExportID: 1, ExportOnly: true, Bounds: geom.RectF{X: 0, Y: 0, W: 64, H: 64}},
				},
			},
		},
	}
	for _, tc := range singlePassCases {
		c.Compile(tc.sc, imrCaps, scene.CullCPU, vp, &plan)
		if plan.MainNeedsDepthPreserve {
			t.Fatalf("%s: expected MainNeedsDepthPreserve=false (DISCARD), got true; passes=%+v", tc.name, plan.Passes)
		}
	}

	// 3. Pass 0 non-ExportOnly Export followed by MainRender(main) MUST preserve depth (D3D12-04).
	scExpMain := &scene.GPUScene{
		Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
		Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1}},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpExport, SpanIdx: 0, ExportID: 2, ExportOnly: false, Bounds: geom.RectF{X: 0, Y: 0, W: 64, H: 64}},
		},
	}
	c.Compile(scExpMain, imrCaps, scene.CullCPU, vp, &plan)
	if !plan.MainNeedsDepthPreserve {
		t.Fatal("expected MainNeedsDepthPreserve=true when Pass 0 non-ExportOnly Export precedes MainRender(main)")
	}

	// 4. Empty layer sets HasDraws=false while parent with child draws propagates HasDraws=true.
	scEmpty := &scene.GPUScene{
		Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
		Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1}},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 0.5, Bounds: geom.RectF{X: 10, Y: 10, W: 40, H: 40}},
			{Kind: scene.LayerOpPop, SpanIdx: 0}, // 0 spans -> empty!
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 0.8, Bounds: geom.RectF{X: 60, Y: 10, W: 80, H: 80}},
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 0.6, Bounds: geom.RectF{X: 70, Y: 20, W: 40, H: 40}},
			{Kind: scene.LayerOpPop, SpanIdx: 1}, // child has span 0
			{Kind: scene.LayerOpPop, SpanIdx: 1}, // parent had 0 direct spans, inherits HasDraws=true from child
		},
	}
	c.Compile(scEmpty, imrCaps, scene.CullCPU, vp, &plan)
	if len(plan.Targets) != 3 {
		t.Fatalf("len(Targets) = %d, want 3", len(plan.Targets))
	}
	if plan.Targets[0].HasDraws {
		t.Fatal("expected empty scratch layer HasDraws=false")
	}
	if !plan.Targets[1].HasDraws || !plan.Targets[2].HasDraws {
		t.Fatalf("expected parent & child HasDraws=true, got parent=%v child=%v", plan.Targets[1].HasDraws, plan.Targets[2].HasDraws)
	}
}

func TestRDGCullDomainForExportOnlyAndCachedSubtree(t *testing.T) {
	sc := &scene.GPUScene{
		Scale: 1, LayoutWidth: 200, LayoutHeight: 200,
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1}, // mainFB
			{FirstItem: 1, ItemCount: 1}, // cached layer direct
			{FirstItem: 2, ItemCount: 1}, // nested opacity child inside cached layer
			{FirstItem: 3, ItemCount: 1}, // ExportOnly
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 1, CacheKey: 42, CacheGen: 1, Bounds: geom.RectF{X: -40, Y: 10, W: 100, H: 80}},
			{Kind: scene.LayerOpPush, SpanIdx: 2, Opacity: 0.5, Bounds: geom.RectF{X: -35, Y: 15, W: 40, H: 40}},
			{Kind: scene.LayerOpPop, SpanIdx: 3},
			{Kind: scene.LayerOpPop, SpanIdx: 3},
			{Kind: scene.LayerOpExport, SpanIdx: 3, SpanCount: 1, ExportID: 7, ExportOnly: true, Bounds: geom.RectF{X: 10, Y: 10, W: 64, H: 64}},
		},
	}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(sc, Caps{Backend: BackendMetal, UnifiedMemory: true, MaxMemorylessDepth: 4}, scene.CullGPU, geom.RectF{W: 200, H: 200}, &plan)

	// Cache miss: spans 1, 2, 3 get CullTargetROI with their target ROIs; span 0 stays CullViewportDirty.
	var specs []scene.SpanCullSpec
	specs = BuildSpanCullSpecs(&plan, len(sc.Spans), make([]bool, len(plan.Targets)), specs)
	if len(specs) != 4 {
		t.Fatalf("len(specs) = %d, want 4", len(specs))
	}
	if specs[0].Domain != scene.CullViewportDirty {
		t.Fatalf("span 0 domain = %v, want CullViewportDirty", specs[0].Domain)
	}
	if specs[1].Domain != scene.CullTargetROI || specs[1].Rect.X != -40 || specs[1].Rect.W != 100 {
		t.Fatalf("cached layer span 1 spec = %+v, want CullTargetROI at X=-40 W=100", specs[1])
	}
	if specs[2].Domain != scene.CullTargetROI || specs[2].Rect.X != -35 || specs[2].Rect.W != 40 {
		t.Fatalf("nested child inside cached layer span 2 spec = %+v, want CullTargetROI at X=-35 W=40", specs[2])
	}
	if specs[3].Domain != scene.CullTargetROI || specs[3].Rect != (geom.RectF{X: 10, Y: 10, W: 64, H: 64}) {
		t.Fatalf("ExportOnly span 3 spec = %+v, want CullTargetROI (10,10,64,64)", specs[3])
	}

	// Cache hit on target 0: spans 1 & 2 get empty CullTargetROI (0 culled items), while ExportOnly span 3 keeps its ROI.
	hits := make([]bool, len(plan.Targets))
	hits[0] = true
	specs = BuildSpanCullSpecs(&plan, len(sc.Spans), hits, specs)
	if specs[1].Domain != scene.CullTargetROI || specs[1].Rect.W != 0 || specs[2].Domain != scene.CullTargetROI || specs[2].Rect.W != 0 {
		t.Fatalf("cache-hit subtree should have empty CullTargetROI: span1=%+v span2=%+v", specs[1], specs[2])
	}
	if specs[3].Domain != scene.CullTargetROI || specs[3].Rect.W != 64 {
		t.Fatalf("ExportOnly span 3 should retain ROI on cache hit: %+v", specs[3])
	}

	allocs := testing.AllocsPerRun(50, func() {
		specs = BuildSpanCullSpecs(&plan, len(sc.Spans), hits, specs)
	})
	if allocs != 0 {
		t.Fatalf("warm BuildSpanCullSpecs allocs = %v, want 0", allocs)
	}
}

func TestMarkPartialDirtySkippedTargets(t *testing.T) {
	// Cached layer T0 [100..200, 0..100] contains a nested blurred opacity child T1 [100..140, 0..100]
	// (producing blur target B1) followed by a direct span S1 of T0, plus an ExportOnly target E0.
	sc := &scene.GPUScene{
		Scale: 1, LayoutWidth: 200, LayoutHeight: 100,
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1}, // mainFB
			{FirstItem: 1, ItemCount: 1}, // T1 child inside T0
			{FirstItem: 2, ItemCount: 1}, // T0 direct span S1
			{FirstItem: 3, ItemCount: 1}, // ExportOnly E0
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 1, CacheKey: 99, CacheGen: 1, Bounds: geom.RectF{X: 100, Y: 0, W: 100, H: 100}},
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 0.5, BlurRadius: 2, Bounds: geom.RectF{X: 100, Y: 0, W: 40, H: 100}},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
			{Kind: scene.LayerOpPop, SpanIdx: 3},
			{Kind: scene.LayerOpExport, SpanIdx: 3, SpanCount: 1, ExportID: 5, ExportOnly: true, Bounds: geom.RectF{X: 150, Y: 0, W: 32, H: 32}},
		},
	}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(sc, Caps{Backend: BackendMetal, UnifiedMemory: true, MaxMemorylessDepth: 4}, scene.CullGPU, geom.RectF{W: 200, H: 100}, &plan)

	if len(plan.Targets) < 4 {
		t.Fatalf("expected >= 4 targets (T0, T1, B1, E0), got %d", len(plan.Targets))
	}

	// Case 1: activeDirty [0..50] is strictly disjoint from T0 [100..200].
	// T0, child T1, and child blur B1 MUST all be marked skipped before pass execution
	// (preventing half-baked T0 cache poisoning), while ExportOnly E0 MUST stay active!
	skipped := make([]bool, len(plan.Targets))
	dirtyDisjoint := []geom.RectF{{X: 0, Y: 0, W: 50, H: 50}}
	MarkPartialDirtySkippedTargets(&plan, dirtyDisjoint, skipped)
	for ti, td := range plan.Targets {
		if td.ExportID != 0 {
			if skipped[ti] {
				t.Fatalf("Export target %d wrongly marked skipped on partialDirty", ti)
			}
			continue
		}
		if !skipped[ti] {
			t.Fatalf("disjoint cached target/descendant %d (storage=%v parent=%d) not marked skipped", ti, td.Storage, td.ParentTargetIdx)
		}
	}

	// Case 2: activeDirty [160..200] overlaps T0 [100..200] ONLY on the right (disjoint from child T1 [100..140]).
	// T0 AND its child T1/B1 MUST ALL stay active so T0 bakes completely without dropping T1!
	clear(skipped)
	dirtyOverlapsT0 := []geom.RectF{{X: 160, Y: 0, W: 40, H: 50}}
	MarkPartialDirtySkippedTargets(&plan, dirtyOverlapsT0, skipped)
	for ti, td := range plan.Targets {
		if skipped[ti] {
			t.Fatalf("active cached target/descendant %d (storage=%v parent=%d) wrongly skipped when parent overlaps dirty", ti, td.Storage, td.ParentTargetIdx)
		}
	}

	allocs := testing.AllocsPerRun(50, func() {
		clear(skipped)
		MarkPartialDirtySkippedTargets(&plan, dirtyDisjoint, skipped)
	})
	if allocs != 0 {
		t.Fatalf("MarkPartialDirtySkippedTargets allocs = %v, want 0", allocs)
	}
}

func TestRDGTBDRDisablesMemlessForCustomAndMaskPropagation(t *testing.T) {
	tbdrCaps := Caps{Backend: BackendMetal, UnifiedMemory: true, MaxMemorylessDepth: DefaultMaxMemorylessDepth}
	vp := geom.RectF{W: 400, H: 300}

	// 1. Custom item inside LayerOpMaskBegin must disable memless on BOTH the mask
	// AND its enclosing LayerOpPush (MT-04), while a clean sibling layer stays memless.
	sc := &scene.GPUScene{
		Scale: 1, LayoutWidth: 400, LayoutHeight: 300,
		SceneFlags: scene.SceneFlagHasCustom,
		Items: []scene.Item{
			{Kind: scene.PackItemKind(scene.KindRect, 0, 0)},
			{Kind: scene.PackItemKind(scene.KindCustom, 0, 0)},
			{Kind: scene.PackItemKind(scene.KindRect, 0, 0)},
		},
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1}, // inside outer LayerOpPush 0
			{FirstItem: 1, ItemCount: 1}, // inside LayerOpMaskBegin 1 (KindCustom!)
			{FirstItem: 2, ItemCount: 1}, // inside sibling LayerOpPush 4 (no custom)
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 0.8, Bounds: geom.RectF{X: 10, Y: 10, W: 100, H: 100}},
			{Kind: scene.LayerOpMaskBegin, SpanIdx: 1, Mask: scene.MaskAlpha, Bounds: geom.RectF{X: 10, Y: 10, W: 100, H: 100}},
			{Kind: scene.LayerOpMaskEnd, SpanIdx: 2},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
			{Kind: scene.LayerOpPush, SpanIdx: 2, Opacity: 0.7, Bounds: geom.RectF{X: 150, Y: 10, W: 100, H: 100}},
			{Kind: scene.LayerOpPop, SpanIdx: 3},
		},
	}
	var c RDGCompiler
	var plan RDGPlan
	c.Compile(sc, tbdrCaps, scene.CullCPU, vp, &plan)
	if len(plan.Targets) != 3 {
		t.Fatalf("len(Targets) = %d, want 3", len(plan.Targets))
	}
	if plan.Targets[0].Memoryless {
		t.Fatal("enclosing LayerOpPush target[0] must NOT be Memoryless when child mask has KindCustom (MT-04)")
	}
	if plan.Targets[1].Memoryless {
		t.Fatal("LayerOpMaskBegin target[1] containing KindCustom must NOT be Memoryless")
	}
	if !plan.Targets[2].Memoryless {
		t.Fatal("clean sibling LayerOpPush target[2] without KindCustom should remain Memoryless")
	}

	// 2. Elided no-op LayerOpPush containing KindCustom inside an outer LayerOpPush must
	// still propagate opHasCustom upward to disable memless on the enclosing layer.
	sc2 := &scene.GPUScene{
		Scale: 1, LayoutWidth: 400, LayoutHeight: 300,
		SceneFlags: scene.SceneFlagHasCustom,
		Items:      []scene.Item{{Kind: scene.PackItemKind(scene.KindCustom, 0, 0)}},
		Spans:      []scene.SpanDesc{{FirstItem: 0, ItemCount: 1}},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 0.6, Bounds: geom.RectF{X: 0, Y: 0, W: 100, H: 100}},
			{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1.0, Blend: scene.BlendNormal, Bounds: geom.RectF{X: 0, Y: 0, W: 100, H: 100}},
			{Kind: scene.LayerOpPop, SpanIdx: 1},
			{Kind: scene.LayerOpPop, SpanIdx: 1},
		},
	}
	c.Compile(sc2, tbdrCaps, scene.CullCPU, vp, &plan)
	if len(plan.Targets) != 1 || plan.Targets[0].Memoryless {
		t.Fatalf("outer layer containing elided no-op custom push must spill off memless: %+v", plan.Targets)
	}

	// 3. Warm Compile with KindCustom stays 0-alloc.
	allocs := testing.AllocsPerRun(50, func() {
		c.Compile(sc, tbdrCaps, scene.CullCPU, vp, &plan)
	})
	if allocs != 0 {
		t.Fatalf("warm TBDR custom RDGCompiler.Compile allocated %.1f times/run (want 0)", allocs)
	}
}

type rdgLogCapture struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *rdgLogCapture) Enabled(context.Context, slog.Level) bool { return true }
func (h *rdgLogCapture) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, r.Clone())
	h.mu.Unlock()
	return nil
}
func (h *rdgLogCapture) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *rdgLogCapture) WithGroup(string) slog.Handler      { return h }

func (h *rdgLogCapture) warnCount(substr string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, r := range h.records {
		if r.Level == slog.LevelWarn && strings.Contains(r.Message, substr) {
			n++
		}
	}
	return n
}

func TestRDGCacheLayerMaxTextureSizeAndWarning(t *testing.T) {
	capH := &rdgLogCapture{}
	logging.SetLogger(slog.New(capH))
	ResetCacheLayerWarnLimiter()
	t.Cleanup(func() {
		logging.SetLogger(nil)
		ResetCacheLayerWarnLimiter()
	})

	mkScene := func(w, h float64) *scene.GPUScene {
		return &scene.GPUScene{
			Scale: 1, LayoutWidth: float32(w), LayoutHeight: float32(h),
			Spans: []scene.SpanDesc{{FirstItem: 0, ItemCount: 1}},
			LayerOps: []scene.LayerOp{
				{Kind: scene.LayerOpPush, SpanIdx: 0, Opacity: 1, CacheKey: 77, CacheGen: 1, Bounds: geom.RectF{W: w, H: h}},
				{Kind: scene.LayerOpPop, SpanIdx: 1},
			},
		}
	}

	var c RDGCompiler
	var plan RDGPlan

	// 1. Caps.MaxTextureSize == 0 falls back to DefaultMaxCacheLayerSize (4096).
	if got := CacheLayerMaxDim(Caps{}); got != DefaultMaxCacheLayerSize {
		t.Fatalf("CacheLayerMaxDim(0) = %d, want %d", got, DefaultMaxCacheLayerSize)
	}
	c.Compile(mkScene(4096, 128), Caps{}, scene.CullCPU, geom.RectF{W: 4096, H: 128}, &plan)
	if len(plan.Targets) != 1 || plan.Targets[0].CacheKey != 77 || plan.CacheLayerRejects != 0 {
		t.Fatalf("4096px cache layer with MaxTextureSize=0 should succeed: targets=%+v rejects=%d", plan.Targets, plan.CacheLayerRejects)
	}

	// 2. Caps.MaxTextureSize = 8192 permits 6000px cached layers (previously rejected by hardcoded 4096).
	caps8k := Caps{Backend: BackendMetal, MaxTextureSize: 8192}
	c.Compile(mkScene(6000, 128), caps8k, scene.CullCPU, geom.RectF{W: 6000, H: 128}, &plan)
	if len(plan.Targets) != 1 || plan.Targets[0].CacheKey != 77 || plan.Targets[0].Width != 6000 || plan.CacheLayerRejects != 0 {
		t.Fatalf("6000px cache layer with MaxTextureSize=8192 should succeed: targets=%+v rejects=%d", plan.Targets, plan.CacheLayerRejects)
	}

	// 3. Exceeding Caps.MaxTextureSize drops CacheKey, increments CacheLayerRejects, and emits a rate-limited warning.
	baseCap := capwarn.Count(capwarn.GPUCacheLayerSize)
	c.Compile(mkScene(8193, 128), caps8k, scene.CullCPU, geom.RectF{W: 8193, H: 128}, &plan)
	if len(plan.Targets) != 1 || plan.Targets[0].CacheKey != 0 || plan.CacheLayerRejects != 1 {
		t.Fatalf("8193px cache layer with MaxTextureSize=8192 must reject: targets=%+v rejects=%d", plan.Targets, plan.CacheLayerRejects)
	}
	if got := capH.warnCount("CacheLayer exceeds MaxTextureSize"); got != 1 {
		t.Fatalf("expected 1 CacheLayer warning, got %d", got)
	}
	if got := capwarn.Count(capwarn.GPUCacheLayerSize) - baseCap; got != 1 {
		t.Fatalf("capwarn GPUCacheLayerSize delta = %d, want 1", got)
	}

	// 4. Subsequent rejects within DefaultWarnInterval still count rejects without spamming logs.
	for range 4 {
		c.Compile(mkScene(8193, 128), caps8k, scene.CullCPU, geom.RectF{W: 8193, H: 128}, &plan)
		if plan.CacheLayerRejects != 1 {
			t.Fatalf("expected CacheLayerRejects=1 on repeated oversize compile, got %d", plan.CacheLayerRejects)
		}
	}
	if got := capH.warnCount("CacheLayer exceeds MaxTextureSize"); got != 1 {
		t.Fatalf("expected rate-limited warning count=1, got %d", got)
	}
	if got := capwarn.Count(capwarn.GPUCacheLayerSize) - baseCap; got != 5 {
		t.Fatalf("capwarn GPUCacheLayerSize cumulative delta = %d, want 5", got)
	}
}

func TestWarnLimiterAndBoundTextureWarning(t *testing.T) {
	var lim WarnLimiter
	emit, sup := lim.Allow(time.Hour)
	if !emit || sup != 0 {
		t.Fatalf("first Allow = (%v, %d), want (true, 0)", emit, sup)
	}
	for range 3 {
		emit, sup = lim.Allow(time.Hour)
		if emit || sup != 0 {
			t.Fatalf("suppressed Allow = (%v, %d), want (false, 0)", emit, sup)
		}
	}
	// With interval=0, next Allow emits and reports the 3 suppressed hits.
	emit, sup = lim.Allow(0)
	if !emit || sup != 3 {
		t.Fatalf("post-window Allow = (%v, %d), want (true, 3)", emit, sup)
	}

	capH := &rdgLogCapture{}
	logger := slog.New(capH)
	lim.Reset()
	baseTex := capwarn.Count(capwarn.GPUTextures)
	WarnBoundTexturesDropped(logger, &lim, 5, 48)
	WarnBoundTexturesDropped(logger, &lim, 2, 48)
	if got := capH.warnCount("bound texture limit"); got != 1 {
		t.Fatalf("WarnBoundTexturesDropped emitted %d warnings, want 1 (rate-limited)", got)
	}
	if got := capwarn.Count(capwarn.GPUTextures) - baseTex; got != 7 {
		t.Fatalf("capwarn GPUTextures delta = %d, want 7", got)
	}
}
