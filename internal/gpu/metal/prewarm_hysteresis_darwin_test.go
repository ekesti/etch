//go:build darwin

package metal

import (
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

func TestDevicePrewarmPopulatesAllPSOsAndClosesCleanly(t *testing.T) {
	dev, err := NewDevice()
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	dev.startPrewarm(mtlPixelFormatBGRA8Unorm)
	dev.waitPrewarm()

	dev.psoMu.Lock()
	psos := dev.psoSets[mtlPixelFormatBGRA8Unorm]
	dev.psoMu.Unlock()
	if psos == nil || psos.unifiedNoDepth == 0 || psos.clearNoDepth == 0 {
		t.Fatalf("expected base BGRA8 PSO set prewarmed, got %+v", psos)
	}
	for _, slot := range []*id{
		func() *id { v := id(dev.psoCull.Load()); return &v }(),
		func() *id { v := id(dev.psoCullSpans.Load()); return &v }(),
		func() *id { v := id(dev.psoCullScatter.Load()); return &v }(),
		func() *id { v := id(dev.psoROIBlur.Load()); return &v }(),
	} {
		if *slot == 0 {
			t.Fatal("expected compute PSO prewarmed")
		}
	}
	for kind := range corePSOCount {
		if kind == corePSOBlitFmt || kind == corePSOBlitLinearFmt {
			continue
		}
		if psos.lazy[kind].Load() == 0 {
			t.Fatalf("expected corePSO %d prewarmed", kind)
		}
	}
	for tier := range tbdrSpec {
		for kind := range tbdrPSOCount {
			for att := range tbdrSpec[tier].numAtts {
				if psos.tiers[tier].pso[kind][att].Load() == 0 {
					t.Fatalf("expected tbdrPSO tier=%d kind=%d att=%d prewarmed", tier, kind, att)
				}
			}
		}
	}
	dev.Close()

	// Closing immediately while prewarm starts must not race or deadlock.
	dev2, err := NewDevice()
	if err != nil {
		t.Fatalf("NewDevice(2): %v", err)
	}
	dev2.startPrewarm(mtlPixelFormatBGRA8Unorm)
	dev2.Close()
}

func TestPrivateStorageHysteresisPreventsChurn(t *testing.T) {
	r, err := NewOffscreenRenderer(64, 64, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	cmd := msg0(r.dev.queue, selCommandBuffer)
	r.mainPassStore, r.tbdrForcePrivate = true, true
	r.updatePrivateStorageHysteresis(1)
	re := r.beginMainRenderPass(cmd, r.offscreenTex, 64, 64, mtlLoadActionClear, [4]float32{}, mtlLoadActionClear, 1)
	msg0(re, selEndEncoding)
	msg0(cmd, selCommit)
	msg0(cmd, selWaitUntilCompleted)

	origDepth, origMem := r.depthTex, r.memColorTex[0]
	if origDepth == 0 || origMem == 0 || !r.depthIsPrivate || !r.memIsPrivate {
		t.Fatalf("expected private depth & memColorTex allocated: depth=%v(%v) mem=%v(%v)", origDepth, r.depthIsPrivate, origMem, r.memIsPrivate)
	}

	// Dropping back to non-private / tbdrAtts==0 must retain Private textures throughout hysteresis.
	r.mainPassStore, r.tbdrForcePrivate = false, false
	for i := range privateDowngradeFrames - 1 {
		r.updatePrivateStorageHysteresis(0)
		if r.depthTex != origDepth || !r.depthIsPrivate || r.memColorTex[0] != origMem || !r.memIsPrivate {
			t.Fatalf("frame %d retired private storage early", i+1)
		}
	}
	cmd2 := msg0(r.dev.queue, selCommandBuffer)
	re2 := r.beginMainRenderPass(cmd2, r.offscreenTex, 64, 64, mtlLoadActionClear, [4]float32{}, mtlLoadActionClear, 0)
	msg0(re2, selEndEncoding)
	msg0(cmd2, selCommit)
	msg0(cmd2, selWaitUntilCompleted)
	if r.depthTex != origDepth || r.memColorTex[0] != origMem {
		t.Fatal("beginMainRenderPass churned private textures before hysteresis elapsed")
	}

	// On frame privateDowngradeFrames, both downgrade cleanly.
	r.updatePrivateStorageHysteresis(0)
	if r.depthTex != 0 || r.depthIsPrivate || r.memColorTex[0] != 0 || r.memIsPrivate {
		t.Fatalf("expected hysteresis downgrade at frame %d: depth=%v(%v) mem=%v(%v)", privateDowngradeFrames, r.depthTex, r.depthIsPrivate, r.memColorTex[0], r.memIsPrivate)
	}
}

func TestAnalyzeMainPassPlanDrawableRead(t *testing.T) {
	scPlain := &scene.GPUScene{}
	planPlain := &gpu.RDGPlan{Passes: []gpu.RDGPass{{Kind: gpu.RDGPassMainRender}}}
	if _, _, _, _, need := analyzeMainPassPlan(scPlain, planPlain, gpu.Resources{}, true); need {
		t.Fatal("plain main pass must not require drawable read")
	}

	// Root ROI backdrop blur (SecondaryTargetIdx < 0) reads the drawable.
	planBlur := &gpu.RDGPlan{Passes: []gpu.RDGPass{{Kind: gpu.RDGPassComputeROIBlur, SecondaryTargetIdx: -1}}}
	if _, _, _, _, need := analyzeMainPassPlan(scPlain, planBlur, gpu.Resources{}, true); !need {
		t.Fatal("root ROI blur must require drawable read")
	}

	// Offscreen non-memoryless ROI blur does not read the drawable.
	planOffBlur := &gpu.RDGPlan{
		Targets: []gpu.RDGTargetDesc{{Width: 32, Height: 32, Memoryless: false}},
		Passes:  []gpu.RDGPass{{Kind: gpu.RDGPassComputeROIBlur, SecondaryTargetIdx: 0}},
	}
	if _, _, _, _, need := analyzeMainPassPlan(scPlain, planOffBlur, gpu.Resources{}, true); need {
		t.Fatal("offscreen non-memoryless ROI blur must not require drawable read")
	}

	// ExportOnly pass renders directly to export RT without reading drawable; blit export reads drawable.
	scExpOnly := &scene.GPUScene{LayerOps: []scene.LayerOp{{ExportOnly: true}}}
	planExpOnly := &gpu.RDGPlan{Passes: []gpu.RDGPass{{Kind: gpu.RDGPassExport, LayerOpIdx: 0, SpanCount: 1}}}
	if _, _, _, _, need := analyzeMainPassPlan(scExpOnly, planExpOnly, gpu.Resources{}, true); need {
		t.Fatal("exportOnly pass must not require drawable read")
	}
	scExpBlit := &scene.GPUScene{LayerOps: []scene.LayerOp{{ExportOnly: false}}}
	if _, _, _, _, need := analyzeMainPassPlan(scExpBlit, planExpOnly, gpu.Resources{}, true); !need {
		t.Fatal("blit export pass must require drawable read")
	}

	// Custom item with CustomBindBackdrop reads drawable.
	var customItem scene.Item
	customItem.Kind = scene.PackItemKind(scene.KindCustom, 0, 0)
	scCustom := &scene.GPUScene{
		SnapGen:        1,
		SceneFlags:     scene.SceneFlagHasCustom,
		Items:          []scene.Item{customItem},
		Bounds:         []scene.CullBounds{{PSOBucket: scene.PackCustomRef(0, 1)}},
		CustomBindings: []scene.CustomTexBinding{{}, {Flags: scene.CustomBindBackdrop}},
	}
	if _, _, _, _, need := analyzeMainPassPlan(scCustom, planPlain, gpu.Resources{}, true); !need {
		t.Fatal("custom item with CustomBindBackdrop must require drawable read")
	}
}

func TestAnalyzeMainPassPlanElidedIdleLayerKeepsPartialDamage(t *testing.T) {
	caps := gpu.Caps{Backend: gpu.BackendMetal, UnifiedMemory: true, MaxMemorylessDepth: gpu.DefaultMaxMemorylessDepth}
	sc := &scene.GPUScene{
		Scale: 1, LayoutWidth: 800, LayoutHeight: 600,
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1},
			{FirstItem: 1, ItemCount: 1, LayerOpIdx: 0},
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, SpanIdx: 1, Opacity: 1.0, Blend: scene.BlendNormal, Bounds: geom.RectF{X: 10, Y: 10, W: 100, H: 40}},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
		},
	}
	var comp gpu.RDGCompiler
	var plan gpu.RDGPlan
	comp.Compile(sc, caps, scene.CullCPU, geom.RectF{W: 800, H: 600}, &plan)

	tbdrAtts, tbdrTier, tbdrPriv, mainStore, needRead := analyzeMainPassPlan(sc, &plan, gpu.Resources{}, true)
	if tbdrAtts != 0 || tbdrTier != -1 || tbdrPriv || mainStore || needRead {
		t.Fatalf("elided idle opacity-1.0 layer forced TBDR/store: atts=%d tier=%d priv=%v store=%v read=%v", tbdrAtts, tbdrTier, tbdrPriv, mainStore, needRead)
	}
	// Even without framebuffer fetch, elided layers must not force mainNeedStore.
	_, _, _, mainStoreNoFBF, _ := analyzeMainPassPlan(sc, &plan, gpu.Resources{}, false)
	if mainStoreNoFBF {
		t.Fatal("elided idle opacity-1.0 layer must not force mainNeedStore when !supportsFBF")
	}

	// Dropping opacity below 1.0 activates TBDR attachment cleanly.
	sc.LayerOps[0].Opacity = 0.5
	comp.Compile(sc, caps, scene.CullCPU, geom.RectF{W: 800, H: 600}, &plan)
	tbdrAtts, tbdrTier, _, _, _ = analyzeMainPassPlan(sc, &plan, gpu.Resources{}, true)
	if tbdrAtts != 1 || tbdrTier != 0 {
		t.Fatalf("active opacity-0.5 layer: atts=%d tier=%d, want 1, 0", tbdrAtts, tbdrTier)
	}
}
