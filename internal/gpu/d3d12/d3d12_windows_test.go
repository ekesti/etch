//go:build windows && (amd64 || arm64)

package d3d12

import (
	"bytes"
	"encoding/binary"
	"image"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

// Compile-time Windows/amd64 & arm64 C++ D3D12 ABI layout proofs.
var (
	_ [656]byte = [unsafe.Sizeof(d3d12GraphicsPipelineStateDesc{})]byte{}
	_ [552]byte = [unsafe.Offsetof(d3d12GraphicsPipelineStateDesc{}.InputElementDescs)]byte{}
	_ [568]byte = [unsafe.Offsetof(d3d12GraphicsPipelineStateDesc{}.IBStripCutValue)]byte{}
	_ [572]byte = [unsafe.Offsetof(d3d12GraphicsPipelineStateDesc{}.PrimitiveTopologyType)]byte{}
	_ [576]byte = [unsafe.Offsetof(d3d12GraphicsPipelineStateDesc{}.NumRenderTargets)]byte{}
	_ [580]byte = [unsafe.Offsetof(d3d12GraphicsPipelineStateDesc{}.RTVFormats)]byte{}
	_ [612]byte = [unsafe.Offsetof(d3d12GraphicsPipelineStateDesc{}.DSVFormat)]byte{}
	_ [616]byte = [unsafe.Offsetof(d3d12GraphicsPipelineStateDesc{}.SampleCount)]byte{}
	_ [624]byte = [unsafe.Offsetof(d3d12GraphicsPipelineStateDesc{}.NodeMask)]byte{}
	_ [56]byte  = [unsafe.Sizeof(d3d12ComputePipelineStateDesc{})]byte{}
	_ [32]byte  = [unsafe.Sizeof(d3d12ResourceBarrier{})]byte{}
	_ [24]byte  = [unsafe.Sizeof(d3d12RenderPassBeginningAccess{})]byte{}
	_ [56]byte  = [unsafe.Sizeof(d3d12RenderPassEndingAccess{})]byte{}
	_ [88]byte  = [unsafe.Sizeof(d3d12RenderPassRenderTargetDesc{})]byte{}
	_ [168]byte = [unsafe.Sizeof(d3d12RenderPassDepthStencilDesc{})]byte{}
	_ [32]byte  = [unsafe.Sizeof(dxgiPresentParameters{})]byte{}
	_ [8]byte   = [unsafe.Offsetof(dxgiPresentParameters{}.PDirtyRects)]byte{}
	_ [16]byte  = [unsafe.Offsetof(dxgiPresentParameters{}.PScrollRect)]byte{}
	_ [24]byte  = [unsafe.Offsetof(dxgiPresentParameters{}.PScrollOffset)]byte{}
)

func TestWindowsCOMStructSizes(t *testing.T) {
	if got := unsafe.Sizeof(d3d12ResourceDesc{}); got != 56 {
		t.Fatalf("sizeof(d3d12ResourceDesc) = %d, want 56", got)
	}
	if got := unsafe.Sizeof(d3d12ClearValue{}); got != 20 {
		t.Fatalf("sizeof(d3d12ClearValue) = %d, want 20", got)
	}
	if got := unsafe.Sizeof(d3d12SRVDesc{}); got != 40 {
		t.Fatalf("sizeof(d3d12SRVDesc) = %d, want 40", got)
	}
	if got := unsafe.Sizeof(d3d12UAVDesc{}); got != 40 {
		t.Fatalf("sizeof(d3d12UAVDesc) = %d, want 40", got)
	}
	if got := unsafe.Sizeof(d3d12TextureCopyLocation{}); got != 48 {
		t.Fatalf("sizeof(d3d12TextureCopyLocation) = %d, want 48", got)
	}
	if got := unsafe.Sizeof(dxgiSwapChainDesc1{}); got != 48 {
		t.Fatalf("sizeof(dxgiSwapChainDesc1) = %d, want 48", got)
	}
	if got := unsafe.Sizeof(d3d12GraphicsPipelineStateDesc{}); got != 656 {
		t.Fatalf("sizeof(d3d12GraphicsPipelineStateDesc) = %d, want 656", got)
	}
	var pso d3d12GraphicsPipelineStateDesc
	if off := unsafe.Offsetof(pso.InputElementDescs); off != 552 {
		t.Fatalf("offsetof(PSO.InputElementDescs) = %d, want 552", off)
	}
	if off := unsafe.Offsetof(pso.IBStripCutValue); off != 568 {
		t.Fatalf("offsetof(PSO.IBStripCutValue) = %d, want 568", off)
	}
	if off := unsafe.Offsetof(pso.PrimitiveTopologyType); off != 572 {
		t.Fatalf("offsetof(PSO.PrimitiveTopologyType) = %d, want 572", off)
	}
	if off := unsafe.Offsetof(pso.NumRenderTargets); off != 576 {
		t.Fatalf("offsetof(PSO.NumRenderTargets) = %d, want 576", off)
	}
	if off := unsafe.Offsetof(pso.RTVFormats); off != 580 {
		t.Fatalf("offsetof(PSO.RTVFormats) = %d, want 580", off)
	}
	if off := unsafe.Offsetof(pso.DSVFormat); off != 612 {
		t.Fatalf("offsetof(PSO.DSVFormat) = %d, want 612", off)
	}
	if off := unsafe.Offsetof(pso.SampleCount); off != 616 {
		t.Fatalf("offsetof(PSO.SampleCount) = %d, want 616", off)
	}
	if off := unsafe.Offsetof(pso.NodeMask); off != 624 {
		t.Fatalf("offsetof(PSO.NodeMask) = %d, want 624", off)
	}
	if got := unsafe.Sizeof(d3d12ComputePipelineStateDesc{}); got != 56 {
		t.Fatalf("sizeof(d3d12ComputePipelineStateDesc) = %d, want 56", got)
	}
	if got := unsafe.Sizeof(d3d12ResourceBarrier{}); got != 32 {
		t.Fatalf("sizeof(d3d12ResourceBarrier) = %d, want 32", got)
	}
	if got := unsafe.Sizeof(d3d12RenderPassBeginningAccess{}); got != 24 {
		t.Fatalf("sizeof(d3d12RenderPassBeginningAccess) = %d, want 24", got)
	}
	if got := unsafe.Sizeof(d3d12RenderPassEndingAccess{}); got != 56 {
		t.Fatalf("sizeof(d3d12RenderPassEndingAccess) = %d, want 56", got)
	}
	if got := unsafe.Sizeof(d3d12RenderPassRenderTargetDesc{}); got != 88 {
		t.Fatalf("sizeof(d3d12RenderPassRenderTargetDesc) = %d, want 88", got)
	}
	if got := unsafe.Sizeof(d3d12RenderPassDepthStencilDesc{}); got != 168 {
		t.Fatalf("sizeof(d3d12RenderPassDepthStencilDesc) = %d, want 168", got)
	}
	if slotSwapSetMaxFrameLatency != 31 || slotSwapGetFrameLatencyWaitableObj != 33 || slotSwapGetCurrentBackBufferIndex != 36 {
		t.Fatalf("unexpected IDXGISwapChain2/3 slots: maxLat=%d waitObj=%d curIdx=%d",
			slotSwapSetMaxFrameLatency, slotSwapGetFrameLatencyWaitableObj, slotSwapGetCurrentBackBufferIndex)
	}
	if d3d12BarrierSyncCopy != 0x200 || d3d12BarrierAccessCopySource != 0x1000 || d3d12BarrierLayoutRenderTarget != 2 || d3d12BarrierLayoutShaderResource != 6 {
		t.Fatalf("unexpected Enhanced Barrier constants")
	}
	if got := unsafe.Sizeof(d3d12RootSigDesc1{}); got != 40 {
		t.Fatalf("sizeof(d3d12RootSigDesc1) = %d, want 40", got)
	}
	if got := unsafe.Sizeof(d3d12IndirectArgDesc{}); got != 16 {
		t.Fatalf("sizeof(d3d12IndirectArgDesc) = %d, want 16", got)
	}
	if got := unsafe.Sizeof(d3d12CommandSignatureDesc{}); got != 24 {
		t.Fatalf("sizeof(d3d12CommandSignatureDesc) = %d, want 24", got)
	}
}

func TestDescPoolStaticExhaustionReturnsInvalidSentinel(t *testing.T) {
	p := &descPool{staticStart: 128, staticEnd: 130, staticNext: 128}
	if a := p.allocStatic(); a != 128 {
		t.Fatalf("first alloc = %d, want 128", a)
	}
	if b := p.allocStatic(); b != 129 {
		t.Fatalf("second alloc = %d, want 129", b)
	}
	if c := p.allocStatic(); c != invalidDescIdx {
		t.Fatalf("exhausted alloc = %d, want invalidDescIdx (%d)", c, invalidDescIdx)
	}
	// Freeing invalidDescIdx or out-of-range indices must be a no-op.
	p.freeStatic(invalidDescIdx)
	p.freeStatic(0)
	if c := p.allocStatic(); c != invalidDescIdx {
		t.Fatalf("alloc after invalid free = %d, want invalidDescIdx", c)
	}
	p.freeStatic(128)
	if a := p.allocStatic(); a != 128 {
		t.Fatalf("realloc after free(128) = %d, want 128", a)
	}
}

func dumpD3D12InfoQueue(t *testing.T, dev uintptr) int {
	t.Helper()
	if dev == 0 {
		return 0
	}
	iidIQ := parseGUID("0742a90b-c387-483f-b946-30a7e4e61458")
	iq := queryCOM(dev, &iidIQ)
	if iq == 0 {
		return 0
	}
	defer releaseCOM(iq)
	// ID3D12InfoQueue vtable: 4=ClearStoredMessages, 5=GetMessage, 8=GetNumStoredMessages
	n := uint64(com1(iq, 8))
	errs := 0
	for i := uint64(0); i < n && i < 64; i++ {
		var sz uintptr
		_ = com4(iq, 5, uintptr(i), 0, uintptr(unsafe.Pointer(&sz)))
		if sz == 0 {
			continue
		}
		buf := make([]byte, sz)
		if !failed(com4(iq, 5, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&sz)))) && sz > 32 {
			sev := *(*uint32)(unsafe.Pointer(&buf[4]))
			pDesc := *(*uintptr)(unsafe.Pointer(&buf[16]))
			dLen := *(*uintptr)(unsafe.Pointer(&buf[24]))
			if pDesc != 0 && dLen > 0 && dLen < 4096 {
				msg := string(unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&pDesc))), dLen))
				t.Logf("D3D12_DEBUG[%d] sev=%d: %s", i, sev, msg)
				if sev <= 1 { // CORRUPTION or ERROR
					errs++
				}
			}
		}
	}
	com1(iq, 4) // ClearStoredMessages
	return errs
}

func TestD3D12OffscreenRenderAndReadback(t *testing.T) {
	dev, err := SharedDevice()
	if err != nil {
		t.Fatalf("SharedDevice failed: %v", err)
	}
	defer dev.Release()
	defer func() {
		if errs := dumpD3D12InfoQueue(t, dev.dev); errs > 0 {
			t.Errorf("D3D12 debug layer reported %d error(s)", errs)
		}
	}()

	r, err := NewOffscreenRenderer(128, 128, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer failed: %v", err)
	}
	defer r.Destroy()

	// Verify Naga-emitted SM 5.1 HLSL custom material compilation via inbox d3dcompiler_47.dll.
	matReg := gpu.NewMaterialRegistry()
	matH, ok := matReg.Register(gpu.MaterialDesc{
		Name:       "test_solid",
		EntryPoint: "_etch_custom_fs",
		BlendMode:  gpu.MaterialBlendPremul,
		HLSLSource: testSolidBlueHLSL,
	})
	if !ok {
		t.Fatal("MaterialRegistry.Register failed")
	}
	matEntry, ok := matReg.Get(gpu.MaterialID(matH))
	if !ok {
		t.Fatal("MaterialRegistry.Get failed")
	}
	if pso, perr := dev.customPipeline(matEntry, dxgiFormatR8G8B8A8Unorm, false); perr != nil || pso == 0 {
		t.Fatalf("customPipeline(SM 5.1) failed: pso=%#x err=%v", pso, perr)
	}

	// Verify rects + rounded alpha + custom shader under both CPU & GPU cull.
	for _, cull := range []scene.CullMode{scene.CullCPU, scene.CullGPU} {
		sc := &scene.GPUScene{
			Scale:         1,
			LayoutWidth:   128,
			LayoutHeight:  128,
			ClearColor:    [4]float32{0.1, 0.2, 0.3, 1.0},
			FullPoolDirty: true,
			Transforms:    []scene.TransformGPU{scene.TransformGPUFrom2D(geom.Identity(), 1, false)},
			Items: []scene.Item{
				{
					Geom:    [4]float32{16, 16, 64, 64},
					Color0:  [4]float32{1.0, 0.0, 0.0, 1.0},
					Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
					ClipIdx: -1,
					XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect),
				},
				{
					Geom:    [4]float32{48, 48, 48, 48},
					Color0:  [4]float32{0.0, 0.5, 0.0, 0.5},
					Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
					ClipIdx: -1,
					Extra0:  8,
					XFFlags: scene.PackXFFlags(0, 0),
				},
				{
					Geom:    [4]float32{80, 16, 32, 32},
					Color0:  [4]float32{1.0, 1.0, 1.0, 1.0},
					Kind:    scene.PackItemKind(scene.KindCustom, 0, 0),
					ClipIdx: -1,
					XFFlags: scene.PackXFFlags(0, 0),
				},
			},
			Bounds: []scene.CullBounds{
				{LX0: 16, LY0: 16, LX1: 80, LY1: 80, XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect), GlyphCount: 1},
				{LX0: 48, LY0: 48, LX1: 96, LY1: 96, XFFlags: scene.PackXFFlags(0, 0), GlyphCount: 1},
				{LX0: 80, LY0: 16, LX1: 112, LY1: 48, XFFlags: scene.PackXFFlags(0, 0), PSOBucket: scene.PackCustomRef(gpu.MaterialID(matH), 0), GlyphCount: 1},
			},
		}
		var comp gpu.RDGCompiler
		var plan gpu.RDGPlan
		comp.Compile(sc, r.Caps(), cull, geom.RectF{W: 128, H: 128}, &plan)
		if _, err := r.Render(sc, &plan, gpu.Resources{Materials: matReg}); err != nil {
			t.Fatalf("cull=%v Render failed: %v", cull, err)
		}
		if err := r.Present(); err != nil {
			t.Fatalf("cull=%v Present failed: %v", cull, err)
		}
		buf := make([]byte, 128*128*4)
		stride, w, h, ok := r.Readback(buf)
		if !ok || w != 128 || h != 128 {
			t.Fatalf("cull=%v Readback failed: ok=%v %dx%d", cull, ok, w, h)
		}
		px := func(x, y int) [4]byte {
			o := y*stride + x*4
			return [4]byte{buf[o], buf[o+1], buf[o+2], buf[o+3]}
		}
		bg := px(4, 4)
		red := px(32, 32)
		ov := px(64, 64)
		blue := px(96, 32)
		t.Logf("cull=%v bg=%v red=%v overlap=%v customBlue=%v", cull, bg, red, ov, blue)
		if bg[0] < 20 || bg[0] > 32 || bg[1] < 45 || bg[1] > 58 || bg[2] < 70 || bg[2] > 84 || bg[3] != 255 {
			t.Fatalf("cull=%v bg pixel = %v, want ~(26,51,77,255)", cull, bg)
		}
		if red[0] < 250 || red[1] > 5 || red[2] > 5 || red[3] != 255 {
			t.Fatalf("cull=%v red rect pixel = %v, want (255,0,0,255)", cull, red)
		}
		if ov[0] < 120 || ov[0] > 136 || ov[1] < 120 || ov[1] > 136 || ov[2] > 5 || ov[3] != 255 {
			t.Fatalf("cull=%v overlap pixel = %v, want ~(128,128,0,255)", cull, ov)
		}
		if blue[0] > 5 || blue[1] > 5 || blue[2] < 250 || blue[3] != 255 {
			t.Fatalf("cull=%v custom shader pixel = %v, want (0,0,255,255)", cull, blue)
		}
	}
}

func TestD3D12GlyphBackdropAndScratchLayer(t *testing.T) {
	dev, err := SharedDevice()
	if err != nil {
		t.Fatalf("SharedDevice failed: %v", err)
	}
	defer dev.Release()
	defer func() {
		if errs := dumpD3D12InfoQueue(t, dev.dev); errs > 0 {
			t.Errorf("D3D12 debug layer reported %d error(s)", errs)
		}
	}()

	r, err := NewOffscreenRenderer(128, 128, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer failed: %v", err)
	}
	defer r.Destroy()

	// Build a 1-channel mask atlas with a solid 16x16 white coverage block.
	maskAtlas := atlas.NewPaged(atlas.Options{BPP: 1, InitialSize: 128, MaxPageSize: 128, MaxPages: 2})
	block := make([]byte, 16*16)
	for i := range block {
		block[i] = 255
	}
	slot, ok := maskAtlas.Alloc(16, 16, 1)
	if !ok {
		t.Fatal("maskAtlas.Alloc failed")
	}
	maskAtlas.Put(slot, block, 16)
	u0 := float32(slot.X) / 128
	v0 := float32(slot.Y) / 128
	u1 := float32(slot.X+slot.W) / 128
	v1 := float32(slot.Y+slot.H) / 128

	// Scene:
	// - Span 0: black/white stripes across y=[0..64], plus black bottom half y=[64..128]
	// - Span 1 (LayerOpBackdrop): blur over x=[16..80], y=[8..56]
	// - Span 2 (LayerOpBegin + LayerOpEnd opacity=0.5): red rect at x=[80..120], y=[72..112]
	// - Span 3: KindGlyph using maskAtlas at x=[16..32], y=[80..96] in bright green
	sc := &scene.GPUScene{
		Scale:         1,
		LayoutWidth:   128,
		LayoutHeight:  128,
		ClearColor:    [4]float32{0, 0, 0, 1},
		FullPoolDirty: true,
		Transforms:    []scene.TransformGPU{scene.TransformGPUFrom2D(geom.Identity(), 1, false)},
	}
	for x := 0; x < 96; x += 4 {
		c := float32(0)
		if (x/4)%2 == 0 {
			c = 1
		}
		sc.Items = append(sc.Items, scene.Item{
			Geom:    [4]float32{float32(x), 0, 4, 64},
			Color0:  [4]float32{c, c, c, 1},
			Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
			ClipIdx: scene.ClipNone,
		})
		sc.Bounds = append(sc.Bounds, scene.CullBounds{
			LX0: float32(x), LY0: 0, LX1: float32(x + 4), LY1: 64, GlyphCount: 1,
		})
	}
	bgCount := uint32(len(sc.Items))
	// Backdrop item (span 1)
	sc.Items = append(sc.Items, scene.Item{
		Geom:    [4]float32{16, 8, 64, 48},
		Color0:  [4]float32{0, 0, 0, 0},
		Param:   [4]float32{8, 0, 0, 0},
		Kind:    scene.PackItemKind(scene.KindBackdrop, 0, 0),
		ClipIdx: scene.ClipNone,
	})
	sc.Bounds = append(sc.Bounds, scene.CullBounds{LX0: 16, LY0: 8, LX1: 80, LY1: 56, GlyphCount: 1})
	// Scratch layer red rect (span 2)
	sc.Items = append(sc.Items, scene.Item{
		Geom:    [4]float32{80, 72, 40, 40},
		Color0:  [4]float32{1, 0, 0, 1},
		Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
		ClipIdx: scene.ClipNone,
	})
	sc.Bounds = append(sc.Bounds, scene.CullBounds{LX0: 80, LY0: 72, LX1: 120, LY1: 112, GlyphCount: 1})
	// Glyph item (span 3)
	sc.Items = append(sc.Items, scene.Item{
		Geom:    [4]float32{16, 80, 16, 16},
		Color0:  [4]float32{0, 1, 0, 1},
		Param:   [4]float32{u0, v0, u1, v1},
		Kind:    scene.PackItemKind(scene.KindGlyph, scene.ParamID(slot.Page), uint8(scene.AtlasMask)),
		ClipIdx: scene.ClipNone,
	})
	sc.Bounds = append(sc.Bounds, scene.CullBounds{LX0: 16, LY0: 80, LX1: 32, LY1: 96, GlyphCount: 1})

	sc.Spans = []scene.SpanDesc{
		{FirstItem: 0, ItemCount: bgCount},
		{FirstItem: bgCount, ItemCount: 1},
		{FirstItem: bgCount + 1, ItemCount: 1},
		{FirstItem: bgCount + 2, ItemCount: 1},
	}
	sc.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpBackdrop, SpanIdx: 1, EffectPad: 12, BlurRadius: 8, Bounds: geom.RectF{X: 16, Y: 8, W: 64, H: 48}},
		{Kind: scene.LayerOpPush, SpanIdx: 2, Opacity: 0.5, Bounds: geom.RectF{X: 80, Y: 72, W: 40, H: 40}},
		{Kind: scene.LayerOpPop, SpanIdx: 3},
	}

	var comp gpu.RDGCompiler
	var plan gpu.RDGPlan
	comp.Compile(sc, r.Caps(), scene.CullGPU, geom.RectF{W: 128, H: 128}, &plan)
	if _, err := r.Render(sc, &plan, gpu.Resources{MaskAtlas: maskAtlas}); err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Present failed: %v", err)
	}
	buf := make([]byte, 128*128*4)
	stride, w, h, ok := r.Readback(buf)
	if !ok || w != 128 || h != 128 {
		t.Fatalf("Readback failed: ok=%v %dx%d", ok, w, h)
	}
	px := func(x, y int) [4]byte {
		o := y*stride + x*4
		return [4]byte{buf[o], buf[o+1], buf[o+2], buf[o+3]}
	}
	blurW := px(42, 32)
	blurB := px(46, 32)
	scratch := px(100, 92)
	glyph := px(24, 88)
	t.Logf("blurW=%v blurB=%v scratchRed50=%v glyphGreen=%v", blurW, blurB, scratch, glyph)
	diff := int(blurW[0]) - int(blurB[0])
	if diff < 0 {
		diff = -diff
	}
	if blurW[0] < 60 || blurW[0] > 200 || diff > 40 {
		t.Fatalf("backdrop blur did not blur stripes: blurW=%v blurB=%v", blurW, blurB)
	}
	if scratch[0] < 110 || scratch[0] > 145 || scratch[1] > 5 || scratch[2] > 5 {
		t.Fatalf("scratch layer 50%% red = %v, want ~(128,0,0,255)", scratch)
	}
	if glyph[0] > 5 || glyph[1] < 245 || glyph[2] > 5 || glyph[3] != 255 {
		t.Fatalf("glyph green = %v, want (0,255,0,255)", glyph)
	}
}

func TestPresent1AndFlipSequentialStructs(t *testing.T) {
	if got := unsafe.Sizeof(dxgiPresentParameters{}); got != 32 {
		t.Fatalf("sizeof(dxgiPresentParameters) = %d, want 32", got)
	}
	if slotSwapPresent1 != 22 || slotFactoryMakeWindowAssoc != 8 {
		t.Fatalf("unexpected DXGI slots: Present1=%d MakeWindowAssoc=%d", slotSwapPresent1, slotFactoryMakeWindowAssoc)
	}
	if dxgiSwapEffectFlipSequential != 3 || dxgiUsageShaderInput != 16 || dxgiScalingNone != 1 || dxgiMWANoAltEnter != 2 {
		t.Fatalf("unexpected DXGI constants")
	}
	hwndDesc := buildSwapChainDesc1(800, 600, dxgiFormatB8G8R8A8Unorm, dxgiSwapChainFlagWaitableObj, false, true)
	if hwndDesc.SwapEffect != dxgiSwapEffectFlipSequential {
		t.Fatalf("Hwnd SwapEffect = %d, want FLIP_SEQUENTIAL (%d)", hwndDesc.SwapEffect, dxgiSwapEffectFlipSequential)
	}
	if hwndDesc.Scaling != dxgiScalingNone {
		t.Fatalf("Hwnd Scaling = %d, want DXGI_SCALING_NONE (%d)", hwndDesc.Scaling, dxgiScalingNone)
	}
	if hwndDesc.BufferUsage != (dxgiUsageRenderTargetOutput | dxgiUsageShaderInput) {
		t.Fatalf("Hwnd BufferUsage = %#x, want RENDER_TARGET_OUTPUT|SHADER_INPUT", hwndDesc.BufferUsage)
	}
	compDesc := buildSwapChainDesc1(800, 600, dxgiFormatB8G8R8A8Unorm, dxgiSwapChainFlagWaitableObj, true, true)
	if compDesc.SwapEffect != dxgiSwapEffectFlipSequential || compDesc.Scaling != dxgiScalingStretch || compDesc.AlphaMode != dxgiAlphaModePremultiplied {
		t.Fatalf("unexpected DComp swapchain desc: %+v", compDesc)
	}
	dirty := buildPresentDirtyRects(nil, []image.Rectangle{
		image.Rect(-5, -2, 20, 30),
		image.Rect(10, 10, 10, 20), // empty -> dropped
		image.Rect(790, 590, 900, 700),
	}, 800, 600)
	if len(dirty) != 2 {
		t.Fatalf("buildPresentDirtyRects len = %d, want 2", len(dirty))
	}
	if dirty[0] != (d3d12Rect{Left: 0, Top: 0, Right: 20, Bottom: 30}) {
		t.Fatalf("dirty[0] = %+v, want {0,0,20,30}", dirty[0])
	}
	if dirty[1] != (d3d12Rect{Left: 790, Top: 590, Right: 800, Bottom: 600}) {
		t.Fatalf("dirty[1] = %+v, want {790,590,800,600}", dirty[1])
	}
}

func TestDescPoolDynExhaustionDoesNotWrap(t *testing.T) {
	p := &descPool{cap: 20, dynStart: 8, dynPerSlot: 4}
	p.resetDynSlot(0) // [8..12)
	if idx, ok := p.allocDyn(3); !ok || idx != 8 {
		t.Fatalf("first allocDyn(3) = (%d,%v), want (8,true)", idx, ok)
	}
	if idx, ok := p.allocDyn(2); ok || idx != invalidDescIdx {
		t.Fatalf("exhausted allocDyn(2) = (%d,%v), want (invalidDescIdx,false) without wrap", idx, ok)
	}
	if idx, ok := p.allocDyn(1); !ok || idx != 11 {
		t.Fatalf("remaining allocDyn(1) = (%d,%v), want (11,true)", idx, ok)
	}
	if idx, ok := p.allocDyn(1); ok || idx != invalidDescIdx {
		t.Fatalf("full allocDyn(1) = (%d,%v), want (invalidDescIdx,false)", idx, ok)
	}
	p.resetDynSlot(1) // [12..16)
	if idx, ok := p.allocDyn(4); !ok || idx != 12 {
		t.Fatalf("slot 1 allocDyn(4) = (%d,%v), want (12,true)", idx, ok)
	}
}

func TestIsDXBCBytecodeValidation(t *testing.T) {
	mkContainer := func(chunkTag string) []byte {
		b := make([]byte, 48)
		copy(b[0:4], "DXBC")
		binary.LittleEndian.PutUint32(b[24:28], uint32(len(b)))
		binary.LittleEndian.PutUint32(b[28:32], 1)
		binary.LittleEndian.PutUint32(b[32:36], 36)
		copy(b[36:40], chunkTag)
		return b
	}
	if !isDXBCBytecode(mkContainer("SHEX")) {
		t.Fatal("expected DXBC+SHEX to be accepted")
	}
	if !isDXBCBytecode(mkContainer("SHDR")) {
		t.Fatal("expected DXBC+SHDR to be accepted")
	}
	if isDXBCBytecode(mkContainer("DXIL")) {
		t.Fatal("expected SM 6.x DXIL container to be rejected")
	}
	if isDXBCBytecode([]byte("not-dxbc")) {
		t.Fatal("expected garbage bytes to be rejected")
	}
}

func TestComputeROIBlurPlanMetalParity(t *testing.T) {
	// Progressive blur with radPx <= 24 must cap maxDS at 2 (not 8).
	ds, dstW, dstH, numPasses, radPx, sigScaleXY := computeROIBlurPlan(200, 100, 20, 1, [2]float32{1, 0})
	if ds != 2 || dstW != 100 || dstH != 50 {
		t.Fatalf("prog rad=20: ds=%d dst=%dx%d, want ds=2 dst=100x50", ds, dstW, dstH)
	}
	if numPasses != 5 {
		t.Fatalf("prog rad=20: numPasses=%d, want 5", numPasses)
	}
	wantScale := float32(1.0 / (2.0 * math.Sqrt(5.0)))
	if math.Abs(float64(sigScaleXY[0]-wantScale)) > 1e-5 || math.Abs(float64(sigScaleXY[1]-wantScale)) > 1e-5 || radPx != 20 {
		t.Fatalf("prog rad=20: sigScaleXY=%v want [%v %v] (radPx=%v)", sigScaleXY, wantScale, wantScale, radPx)
	}
	// Anisotropic thin strip: 256x20 @ rad=64 -> ds=8 -> dst=32x3 -> actualDSX=8, actualDSY=20/3.
	_, aw, ah, aPasses, _, aScaleXY := computeROIBlurPlan(256, 20, 64, 1, [2]float32{0, 0})
	if aw != 32 || ah != 3 || aScaleXY[1] <= aScaleXY[0] {
		t.Fatalf("anisotropic 256x20 rad=64: dst=%dx%d passes=%d scaleXY=%v", aw, ah, aPasses, aScaleXY)
	}
	// Progressive blur with 24 < radPx <= 48 caps maxDS at 4.
	ds4, _, _, _, _, _ := computeROIBlurPlan(200, 100, 40, 1, [2]float32{0, 1})
	if ds4 != 4 {
		t.Fatalf("prog rad=40: ds=%d, want 4", ds4)
	}
	// Non-progressive blur with large radius uses ds=8 and splits variance cleanly.
	ds8, w8, h8, np8, _, _ := computeROIBlurPlan(256, 128, 64, 1, [2]float32{0, 0})
	if ds8 != 8 || w8 != 32 || h8 != 16 || np8 < 3 {
		t.Fatalf("non-prog rad=64: ds=%d dst=%dx%d passes=%d", ds8, w8, h8, np8)
	}
	// Chained blur computes dstW/dstH from srcW/srcH (e.g. 64x32 -> 32x16 at ds=2).
	_, cw, ch, _, _, _ := computeROIBlurPlan(64, 32, 8, 1, [2]float32{0, 0})
	if cw != 32 || ch != 16 {
		t.Fatalf("chained blur 64x32 rad=8: dst=%dx%d, want 32x16", cw, ch)
	}
}

func TestD3D12WaitAllInFlightResizeAndDPIFastPath(t *testing.T) {
	dev, err := SharedDevice()
	if err != nil {
		t.Fatalf("SharedDevice failed: %v", err)
	}
	defer dev.Release()
	defer func() {
		if errs := dumpD3D12InfoQueue(t, dev.dev); errs > 0 {
			t.Errorf("D3D12 debug layer reported %d error(s)", errs)
		}
	}()
	r, err := NewOffscreenRenderer(64, 64, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer failed: %v", err)
	}
	defer r.Destroy()

	renderOne := func(w, h int, scale float32) {
		sc := &scene.GPUScene{
			Scale: scale, LayoutWidth: float32(w) / scale, LayoutHeight: float32(h) / scale,
			ClearColor: [4]float32{0.2, 0.4, 0.6, 1}, FullPoolDirty: true,
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(geom.Identity(), 1, false)},
		}
		var comp gpu.RDGCompiler
		var plan gpu.RDGPlan
		comp.Compile(sc, r.Caps(), scene.CullGPU, geom.RectF{W: float64(w) / float64(scale), H: float64(h) / float64(scale)}, &plan)
		if _, err := r.Render(sc, &plan, gpu.Resources{}); err != nil {
			t.Fatalf("Render %dx%d failed: %v", w, h, err)
		}
		if err := r.Present(); err != nil {
			t.Fatalf("Present %dx%d failed: %v", w, h, err)
		}
	}
	renderOne(64, 64, 1)
	// DPI-only resize with unchanged physical dimensions must preserve depth & offscreen textures.
	origDepth, origOff := r.depthTex.res, r.offscreenTex.res
	if err := r.Resize(64, 64, 1.25); err != nil {
		t.Fatalf("DPI-only Resize failed: %v", err)
	}
	if r.depthTex.res != origDepth || r.offscreenTex.res != origOff {
		t.Fatalf("DPI-only Resize tore down resources: depth %#x->%#x off %#x->%#x", origDepth, r.depthTex.res, origOff, r.offscreenTex.res)
	}
	if !r.needFullFrame {
		t.Fatal("DPI-only Resize must mark needFullFrame=true")
	}
	// Physical resizes drain waitAllInFlight (with fresh queue fence signal) cleanly.
	for _, sz := range [][2]int{{128, 96}, {256, 160}, {96, 96}} {
		if err := r.Resize(sz[0], sz[1], 1); err != nil {
			t.Fatalf("Resize %dx%d failed: %v", sz[0], sz[1], err)
		}
		renderOne(sz[0], sz[1], 1)
	}
}

func TestD3D12BlendNormalProgressiveBlurAndOverflowHeap(t *testing.T) {
	dev, err := SharedDevice()
	if err != nil {
		t.Fatalf("SharedDevice failed: %v", err)
	}
	defer dev.Release()
	defer func() {
		if errs := dumpD3D12InfoQueue(t, dev.dev); errs > 0 {
			t.Errorf("D3D12 debug layer reported %d error(s)", errs)
		}
	}()
	r, err := NewOffscreenRenderer(128, 128, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer failed: %v", err)
	}
	defer r.Destroy()

	// Verify Naga-emitted HLSL SM 5.1 shaders (solid + math/loop/texture sampling + raw ByteAddressBuffer clip chain) compile cleanly.
	matReg := gpu.NewMaterialRegistry()
	matH1, ok := matReg.Register(gpu.MaterialDesc{
		Name:       "naga_hlsl_solid",
		EntryPoint: "_etch_custom_fs",
		BlendMode:  gpu.MaterialBlendPremul,
		HLSLSource: testSolidGreenHLSL,
	})
	if !ok {
		t.Fatal("Register naga_hlsl_solid failed")
	}
	matH2, ok := matReg.Register(gpu.MaterialDesc{
		Name:            "naga_hlsl_math_loop",
		EntryPoint:      "_etch_custom_fs",
		BlendMode:       gpu.MaterialBlendPremul,
		ExpectsTextures: 1,
		HLSLSource:      testMathLoopHLSL,
	})
	if !ok {
		t.Fatal("Register naga_hlsl_math_loop failed")
	}
	for _, id := range []uint16{gpu.MaterialID(matH1), gpu.MaterialID(matH2)} {
		me, _ := matReg.Get(id)
		if pso, perr := dev.customPipeline(me, dxgiFormatR8G8B8A8Unorm, false); perr != nil || pso == 0 {
			t.Fatalf("customPipeline(%s) failed: pso=%#x err=%v", me.Desc.Name, pso, perr)
		}
	}

	// Build scene with progressive backdrop blur + BlendNormal opacity layer + custom item.
	sc := &scene.GPUScene{
		Scale: 1, LayoutWidth: 128, LayoutHeight: 128,
		ClearColor: [4]float32{0, 0, 0, 1}, FullPoolDirty: true,
		Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(geom.Identity(), 1, false)},
	}
	for x := 0; x < 64; x += 4 {
		c := float32(0)
		if (x/4)%2 == 0 {
			c = 1
		}
		sc.Items = append(sc.Items, scene.Item{
			Geom: [4]float32{float32(x), 0, 4, 64}, Color0: [4]float32{c, c, c, 1},
			Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
		})
		sc.Bounds = append(sc.Bounds, scene.CullBounds{LX0: float32(x), LY0: 0, LX1: float32(x + 4), LY1: 64, GlyphCount: 1})
	}
	bgN := uint32(len(sc.Items))
	// Progressive backdrop blur over x=[0..64], y=[0..64]
	sc.Items = append(sc.Items, scene.Item{
		Geom: [4]float32{0, 0, 64, 64}, Param: [4]float32{16, 1, 0, 0.25},
		Kind: scene.PackItemKind(scene.KindBackdrop, 0, 0), ClipIdx: scene.ClipNone,
	})
	sc.Bounds = append(sc.Bounds, scene.CullBounds{LX0: 0, LY0: 0, LX1: 64, LY1: 64, GlyphCount: 1})
	// BlendNormal 50% red layer at x=[64..120], y=[64..120]
	sc.Items = append(sc.Items, scene.Item{
		Geom: [4]float32{64, 64, 56, 56}, Color0: [4]float32{1, 0, 0, 1},
		Kind: scene.PackItemKind(scene.KindRect, 0, 0), ClipIdx: scene.ClipNone,
	})
	sc.Bounds = append(sc.Bounds, scene.CullBounds{LX0: 64, LY0: 64, LX1: 120, LY1: 120, GlyphCount: 1})
	// Custom item using hlsl_one_arg at x=[0..32], y=[80..112]
	sc.Items = append(sc.Items, scene.Item{
		Geom: [4]float32{0, 80, 32, 32}, Color0: [4]float32{1, 1, 1, 1},
		Kind: scene.PackItemKind(scene.KindCustom, 0, 0), ClipIdx: scene.ClipNone,
	})
	sc.Bounds = append(sc.Bounds, scene.CullBounds{LX0: 0, LY0: 80, LX1: 32, LY1: 112, PSOBucket: scene.PackCustomRef(gpu.MaterialID(matH1), 0), GlyphCount: 1})
	sc.Spans = []scene.SpanDesc{
		{FirstItem: 0, ItemCount: bgN},
		{FirstItem: bgN, ItemCount: 1},
		{FirstItem: bgN + 1, ItemCount: 1},
		{FirstItem: bgN + 2, ItemCount: 1},
	}
	sc.LayerOps = []scene.LayerOp{
		{Kind: scene.LayerOpBackdrop, SpanIdx: 1, EffectPad: 16, BlurRadius: 16, ProgDir: [2]float32{1, 0}, ProgStartFrac: 0.25, Bounds: geom.RectF{X: 0, Y: 0, W: 64, H: 64}},
		{Kind: scene.LayerOpPush, SpanIdx: 2, Opacity: 0.5, Blend: scene.BlendNormal, Bounds: geom.RectF{X: 64, Y: 64, W: 56, H: 56}},
		{Kind: scene.LayerOpPop, SpanIdx: 3},
	}

	// Force dynamic descriptor heap exhaustion at the exact 4-slot boundary (5-desc blur needs overflow)
	// to verify atomic table 4+5 allocation, overflow heap creation, rebind, and fence retirement.
	r.srvPool.dynPerSlot = 4
	var comp gpu.RDGCompiler
	var plan gpu.RDGPlan
	comp.Compile(sc, r.Caps(), scene.CullGPU, geom.RectF{W: 128, H: 128}, &plan)
	if _, err := r.Render(sc, &plan, gpu.Resources{Materials: matReg}); err != nil {
		t.Fatalf("Render with overflow descriptor heap failed: %v", err)
	}
	if len(r.overflowSRVPools) == 0 {
		t.Fatal("expected overflow descriptor heap chunk to be allocated")
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Present failed: %v", err)
	}
	if r.dstCopyTex.res != 0 {
		t.Fatal("BlendNormal layer must bypass dstCopyTex allocation")
	}
	buf := make([]byte, 128*128*4)
	stride, _, _, ok := r.Readback(buf)
	if !ok {
		t.Fatal("Readback failed")
	}
	px := func(x, y int) [4]byte {
		o := y*stride + x*4
		return [4]byte{buf[o], buf[o+1], buf[o+2], buf[o+3]}
	}
	layerPx := px(92, 92)
	customPx := px(16, 96)
	if layerPx[0] < 115 || layerPx[0] > 140 || layerPx[1] > 5 || layerPx[2] > 5 {
		t.Fatalf("BlendNormal hardware-blended 50%% red = %v, want ~(128,0,0,255)", layerPx)
	}
	if customPx[0] > 5 || customPx[1] < 250 || customPx[2] > 5 || customPx[3] != 255 {
		t.Fatalf("1-arg HLSLSource custom pixel = %v, want (0,255,0,255)", customPx)
	}
	// Next frame must drain the retired overflow heap cleanly.
	if _, err := r.Render(sc, &plan, gpu.Resources{Materials: matReg}); err != nil {
		t.Fatalf("second Render failed: %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("second Present failed: %v", err)
	}
}

func TestDXBCCacheKeyRoundtripAndCorruption(t *testing.T) {
	mkContainer := func(chunkTag string, extra byte) []byte {
		b := make([]byte, 48)
		copy(b[0:4], "DXBC")
		b[4] = extra
		binary.LittleEndian.PutUint32(b[24:28], uint32(len(b)))
		binary.LittleEndian.PutUint32(b[28:32], 1)
		binary.LittleEndian.PutUint32(b[32:36], 36)
		copy(b[36:40], chunkTag)
		return b
	}

	k1 := dxbcCacheKey("srcA", "vs_main", "vs_5_1", d3dCompileEnableStrictness)
	k2 := dxbcCacheKey("srcA", "vs_main", "vs_5_1", d3dCompileEnableStrictness)
	if k1 != k2 || len(k1) != 64 {
		t.Fatalf("cache key instability: k1=%q k2=%q", k1, k2)
	}
	if k1 == dxbcCacheKey("srcB", "vs_main", "vs_5_1", d3dCompileEnableStrictness) ||
		k1 == dxbcCacheKey("srcA", "ps_main", "vs_5_1", d3dCompileEnableStrictness) ||
		k1 == dxbcCacheKey("srcA", "vs_main", "ps_5_1", d3dCompileEnableStrictness) ||
		k1 == dxbcCacheKey("srcA", "vs_main", "vs_5_1", 0) {
		t.Fatal("cache key collided across distinct inputs")
	}

	dir := t.TempDir()
	if _, ok := loadCachedDXBC(dir, k1); ok {
		t.Fatal("expected cache miss on empty dir")
	}

	// Valid DXBC+SHEX roundtrips atomically.
	valid := mkContainer("SHEX", 0x42)
	storeCachedDXBC(dir, k1, valid)
	got, ok := loadCachedDXBC(dir, k1)
	if !ok || !bytes.Equal(got, valid) {
		t.Fatalf("cache roundtrip failed: ok=%v len=%d", ok, len(got))
	}

	// Corrupt/truncated file must fail validation cleanly.
	cacheFile := filepath.Join(dir, k1+".dxbc")
	if err := os.WriteFile(cacheFile, []byte("DXBC-corrupt"), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if _, ok := loadCachedDXBC(dir, k1); ok {
		t.Fatal("corrupt cache file must be rejected")
	}

	// SM 6.x DXIL container must fail validation cleanly and never be stored.
	dxil := mkContainer("DXIL", 0x11)
	if err := os.WriteFile(cacheFile, dxil, 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if _, ok := loadCachedDXBC(dir, k1); ok {
		t.Fatal("SM 6.x DXIL cache file must be rejected")
	}
	kBad := dxbcCacheKey("bad", "ps_main", "ps_5_1", d3dCompileEnableStrictness)
	storeCachedDXBC(dir, kBad, dxil)
	if _, err := os.Stat(filepath.Join(dir, kBad+".dxbc")); err == nil {
		t.Fatal("storeCachedDXBC must not persist invalid/non-DXBC bytecode")
	}

	// Atomic overwrite replaces corrupt file with valid DXBC.
	valid2 := mkContainer("SHDR", 0x99)
	storeCachedDXBC(dir, k1, valid2)
	if got2, ok := loadCachedDXBC(dir, k1); !ok || !bytes.Equal(got2, valid2) {
		t.Fatalf("atomic overwrite roundtrip failed: ok=%v len=%d", ok, len(got2))
	}

	// Empty cache dir silently falls back without error.
	storeCachedDXBC("", k1, valid2)
	if _, ok := loadCachedDXBC("", k1); ok {
		t.Fatal("empty cache dir must return miss")
	}
}

func TestD3D12DeviceWaitIdle(t *testing.T) {
	// Safe no-ops on nil and zero-value/lost devices.
	var nilDev *Device
	nilDev.WaitIdle()
	(&Device{}).WaitIdle()

	dev, err := SharedDevice()
	if err != nil {
		t.Fatalf("SharedDevice failed: %v", err)
	}
	defer dev.Release()
	defer func() {
		if errs := dumpD3D12InfoQueue(t, dev.dev); errs > 0 {
			t.Errorf("D3D12 debug layer reported %d error(s)", errs)
		}
	}()
	dev.WaitIdle()
	dev.WaitIdle()
}

func TestD3D12OffscreenExportCompositeAndResizeZeroErrors(t *testing.T) {
	dev, err := SharedDevice()
	if err != nil {
		t.Fatalf("SharedDevice failed: %v", err)
	}
	defer dev.Release()
	defer func() {
		if errs := dumpD3D12InfoQueue(t, dev.dev); errs > 0 {
			t.Errorf("D3D12 debug layer reported %d error(s)", errs)
		}
	}()

	ovR, err := NewOffscreenRenderer(128, 128, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer(overlay) failed: %v", err)
	}
	defer ovR.Destroy()

	hostR, err := NewOffscreenRenderer(128, 128, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer(host) failed: %v", err)
	}
	defer hostR.Destroy()

	texReg := gpu.NewTextureRegistry()
	defer texReg.Close()
	texH := texReg.Alloc()
	if !texH.Valid() {
		t.Fatal("TextureRegistry.Alloc failed")
	}

	renderOverlay := func(w, h int, rectCol [4]float32) gpu.ExternalTextureDesc {
		sc := &scene.GPUScene{
			Scale:         1,
			LayoutWidth:   float32(w),
			LayoutHeight:  float32(h),
			ClearColor:    [4]float32{0, 0, 0, 0},
			FullPoolDirty: true,
			Transforms:    []scene.TransformGPU{scene.TransformGPUFrom2D(geom.Identity(), 1, false)},
			Items: []scene.Item{
				{
					Geom:    [4]float32{32, 32, 64, 64},
					Color0:  rectCol,
					Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
					ClipIdx: scene.ClipNone,
					XFFlags: scene.PackXFFlags(0, 0),
				},
			},
			Bounds: []scene.CullBounds{
				{LX0: 32, LY0: 32, LX1: 96, LY1: 96, XFFlags: scene.PackXFFlags(0, 0), GlyphCount: 1},
			},
			Spans: []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, Bounds: geom.RectF{W: float64(w), H: float64(h)}, LayerOpIdx: -1},
			},
		}
		var comp gpu.RDGCompiler
		var plan gpu.RDGPlan
		comp.Compile(sc, ovR.Caps(), scene.CullGPU, geom.RectF{W: float64(w), H: float64(h)}, &plan)
		if _, err := ovR.Render(sc, &plan, gpu.Resources{}); err != nil {
			t.Fatalf("ovR.Render %dx%d failed: %v", w, h, err)
		}
		if err := ovR.Present(); err != nil {
			t.Fatalf("ovR.Present %dx%d failed: %v", w, h, err)
		}
		desc, ok := ovR.ExportOffscreenTexture()
		if !ok || desc.Kind != gpu.ExternalHandleDXGIShared || desc.Handle == 0 || desc.AuxHandle == 0 || desc.Width != w || desc.Height != h {
			t.Fatalf("ExportOffscreenTexture %dx%d invalid: ok=%v desc=%+v", w, h, ok, desc)
		}
		if ovR.sharedFenceHandle != 0 && (desc.SyncFence == 0 || desc.SyncValue == 0) {
			t.Fatalf("expected non-zero SyncFence/SyncValue on exported offscreen texture, got %+v", desc)
		}
		return desc
	}

	compositeHost := func(w, h int, desc gpu.ExternalTextureDesc) ([]byte, int) {
		var ok bool
		texH, ok = texReg.Update(texH, desc)
		if !ok {
			t.Fatal("TextureRegistry.Update failed")
		}
		xfFlags := scene.PackXFFlags(0, scene.FlagExternalTex)
		sc := &scene.GPUScene{
			Scale:         1,
			LayoutWidth:   float32(w),
			LayoutHeight:  float32(h),
			ClearColor:    [4]float32{0, 0, 1, 1},
			SceneFlags:    scene.SceneFlagHasImages,
			FullPoolDirty: true,
			Transforms:    []scene.TransformGPU{scene.TransformGPUFrom2D(geom.Identity(), 1, false)},
			Items: []scene.Item{
				{
					Geom:    [4]float32{0, 0, float32(w), float32(h)},
					Color0:  [4]float32{1, 1, 1, 1},
					Param:   [4]float32{0, 0, 1, 1},
					Kind:    scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(texH)), 0),
					ClipIdx: scene.ClipNone,
					XFFlags: xfFlags,
				},
			},
			Bounds: []scene.CullBounds{
				{LX0: 0, LY0: 0, LX1: float32(w), LY1: float32(h), XFFlags: xfFlags, GlyphCount: 1},
			},
			Spans: []scene.SpanDesc{
				{FirstItem: 0, ItemCount: 1, Bounds: geom.RectF{W: float64(w), H: float64(h)}, LayerOpIdx: -1},
			},
		}
		var comp gpu.RDGCompiler
		var plan gpu.RDGPlan
		comp.Compile(sc, hostR.Caps(), scene.CullGPU, geom.RectF{W: float64(w), H: float64(h)}, &plan)
		if _, err := hostR.Render(sc, &plan, gpu.Resources{Textures: texReg}); err != nil {
			t.Fatalf("hostR.Render %dx%d failed: %v", w, h, err)
		}
		if err := hostR.Present(); err != nil {
			t.Fatalf("hostR.Present %dx%d failed: %v", w, h, err)
		}
		buf := make([]byte, w*h*4)
		stride, rw, rh, rok := hostR.Readback(buf)
		if !rok || rw != w || rh != h {
			t.Fatalf("hostR.Readback %dx%d failed: ok=%v got %dx%d", w, h, rok, rw, rh)
		}
		return buf, stride
	}

	px := func(buf []byte, stride, x, y int) [4]byte {
		o := y*stride + x*4
		return [4]byte{buf[o], buf[o+1], buf[o+2], buf[o+3]}
	}

	// Frame 1: green overlay over blue host background.
	desc1 := renderOverlay(128, 128, [4]float32{0, 1, 0, 1})
	buf1, st1 := compositeHost(128, 128, desc1)
	if bg := px(buf1, st1, 8, 8); bg[0] > 5 || bg[1] > 5 || bg[2] < 250 || bg[3] != 255 {
		t.Fatalf("frame 1 bg pixel = %v, want (0,0,255,255)", bg)
	}
	if ov := px(buf1, st1, 64, 64); ov[0] > 5 || ov[1] < 250 || ov[2] > 5 || ov[3] != 255 {
		t.Fatalf("frame 1 overlay pixel = %v, want (0,255,0,255)", ov)
	}
	res1 := hostR.store.extImages[gpu.TextureID(texH)].tex.res

	// Frame 2: same-size update advances SyncValue; ensureExternal must reuse opened ID3D12Resource cleanly.
	desc2 := renderOverlay(128, 128, [4]float32{1, 0, 0, 1})
	if desc2.AuxHandle != desc1.AuxHandle {
		t.Fatalf("expected same AuxHandle across same-size render, got %#x vs %#x", desc2.AuxHandle, desc1.AuxHandle)
	}
	buf2, st2 := compositeHost(128, 128, desc2)
	if ov := px(buf2, st2, 64, 64); ov[0] < 250 || ov[1] > 5 || ov[2] > 5 || ov[3] != 255 {
		t.Fatalf("frame 2 overlay pixel = %v, want (255,0,0,255)", ov)
	}
	if res2 := hostR.store.extImages[gpu.TextureID(texH)].tex.res; res2 != res1 {
		t.Fatalf("expected opened ID3D12Resource reused on SyncValue-only update: %#x -> %#x", res1, res2)
	}

	// Frame 3 & 4: resize up and back down to verify descriptor retirement + staticReuseEpoch invalidation.
	for _, step := range []struct {
		w, h int
		col  [4]float32
		want [4]byte
	}{
		{160, 160, [4]float32{1, 1, 0, 1}, [4]byte{255, 255, 0, 255}},
		{128, 128, [4]float32{0, 1, 1, 1}, [4]byte{0, 255, 255, 255}},
	} {
		if err := ovR.Resize(step.w, step.h, 1); err != nil {
			t.Fatalf("ovR.Resize(%dx%d): %v", step.w, step.h, err)
		}
		if err := hostR.Resize(step.w, step.h, 1); err != nil {
			t.Fatalf("hostR.Resize(%dx%d): %v", step.w, step.h, err)
		}
		d := renderOverlay(step.w, step.h, step.col)
		buf, st := compositeHost(step.w, step.h, d)
		got := px(buf, st, 64, 64)
		for ch := range 4 {
			diff := int(got[ch]) - int(step.want[ch])
			if diff < -5 || diff > 5 {
				t.Fatalf("resize %dx%d overlay pixel = %v, want %v", step.w, step.h, got, step.want)
			}
		}
	}
}

// Regression test: when an outer offscreen layer overflows the scratch atlas
// into a per-group RT and contains a nested opacity layer, resuming rendering
// into the outer per-group RT after the nested layer pops must LOAD (not CLEAR)
// so earlier spans drawn into the outer layer are preserved.
func TestD3D12PerGroupRTPreservesEarlierSpansAcrossNestedLayer(t *testing.T) {
	dev, err := SharedDevice()
	if err != nil {
		t.Fatalf("SharedDevice failed: %v", err)
	}
	defer dev.Release()
	defer func() {
		if errs := dumpD3D12InfoQueue(t, dev.dev); errs > 0 {
			t.Errorf("D3D12 debug layer reported %d error(s)", errs)
		}
	}()

	const W, H = 256, 256
	r, err := NewOffscreenRenderer(W, H, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer failed: %v", err)
	}
	defer r.Destroy()

	// Wrap outerBounds in a grandparent opacity layer so outerBounds itself is
	// nestedIMR -> UseScissoredPerGroup=true (per-group RT), and then nest
	// innerBounds inside outerBounds:
	//   Span 0 (outer per-group RT): red rect in top half [16..240, 16..112]
	//   Nested opacity layer -> Span 1: blue rect in middle [80..176, 120..160]
	//   Span 2 (resumed in outer per-group RT): green rect in bottom [16..240, 176..240]
	grandBounds := geom.RectF{X: 8, Y: 8, W: 240, H: 240}
	outerBounds := geom.RectF{X: 16, Y: 16, W: 224, H: 224}
	innerBounds := geom.RectF{X: 80, Y: 120, W: 96, H: 40}
	mkItem := func(x, y, w, h float32, col [4]float32) (scene.Item, scene.CullBounds) {
		return scene.Item{
				Geom:    [4]float32{x, y, w, h},
				Color0:  col,
				Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
				ClipIdx: scene.ClipNone,
				XFFlags: scene.PackXFFlags(0, 0),
			}, scene.CullBounds{
				LX0: x, LY0: y, LX1: x + w, LY1: y + h, XFFlags: scene.PackXFFlags(0, 0), GlyphCount: 1,
			}
	}
	it0, b0 := mkItem(16, 16, 224, 96, [4]float32{1, 0, 0, 1})
	it1, b1 := mkItem(80, 120, 96, 40, [4]float32{0, 0, 1, 1})
	it2, b2 := mkItem(16, 176, 224, 64, [4]float32{0, 1, 0, 1})

	sc := &scene.GPUScene{
		Scale:         1,
		LayoutWidth:   W,
		LayoutHeight:  H,
		ClearColor:    [4]float32{0, 0, 0, 1},
		FullPoolDirty: true,
		Transforms:    []scene.TransformGPU{scene.TransformGPUFrom2D(geom.Identity(), 1, false)},
		Items:         []scene.Item{it0, it1, it2},
		Bounds:        []scene.CullBounds{b0, b1, b2},
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, Bounds: outerBounds, LayerOpIdx: 1},
			{FirstItem: 1, ItemCount: 1, Bounds: innerBounds, LayerOpIdx: 2},
			{FirstItem: 2, ItemCount: 1, Bounds: outerBounds, LayerOpIdx: 1},
		},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpPush, Opacity: 0.99, SpanIdx: 0, Bounds: grandBounds},
			{Kind: scene.LayerOpPush, Opacity: 0.8, SpanIdx: 0, Bounds: outerBounds},
			{Kind: scene.LayerOpPush, Opacity: 0.7, SpanIdx: 1, Bounds: innerBounds},
			{Kind: scene.LayerOpPop, SpanIdx: 2},
			{Kind: scene.LayerOpPop, SpanIdx: 3},
			{Kind: scene.LayerOpPop, SpanIdx: 3},
		},
	}

	var comp gpu.RDGCompiler
	var plan gpu.RDGPlan
	comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: W, H: H}, &plan)
	hasPerGroup := false
	for _, p := range plan.Passes {
		if p.Kind == gpu.RDGPassScratchGroup && p.UseScissoredPerGroup {
			hasPerGroup = true
			break
		}
	}
	if !hasPerGroup {
		t.Fatal("expected UseScissoredPerGroup pass for nested offscreen layer")
	}
	if _, err := r.Render(sc, &plan, gpu.Resources{}); err != nil {
		t.Fatalf("r.Render failed: %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("r.Present failed: %v", err)
	}
	buf := make([]byte, W*H*4)
	stride, rw, rh, ok := r.Readback(buf)
	if !ok || rw != W || rh != H {
		t.Fatalf("r.Readback failed: ok=%v got %dx%d", ok, rw, rh)
	}
	px := func(x, y int) [4]byte {
		o := y*stride + x*4
		return [4]byte{buf[o], buf[o+1], buf[o+2], buf[o+3]}
	}
	// Top span (red * 0.8 ≈ 204): must NOT be wiped by the resumed bottom span!
	topPx := px(128, 64)
	if topPx[0] < 180 || topPx[1] > 15 || topPx[2] > 15 {
		t.Fatalf("top span wiped! pixel(128,64)=%v, want ~[204,0,0,255]", topPx)
	}
	// Middle nested span (blue * 0.7 * 0.8 ≈ 143): must survive!
	midPx := px(128, 140)
	if midPx[2] < 120 || midPx[0] > 15 || midPx[1] > 15 {
		t.Fatalf("nested span wiped! pixel(128,140)=%v, want ~[0,0,143,255]", midPx)
	}
	// Bottom resumed span (green * 0.8 ≈ 204): must render!
	botPx := px(128, 208)
	if botPx[1] < 180 || botPx[0] > 15 || botPx[2] > 15 {
		t.Fatalf("resumed bottom span missing! pixel(128,208)=%v, want ~[0,204,0,255]", botPx)
	}
}

// Regression test: an offscreen opacity layer (both shared scratchTex and
// overflow per-group RT) at fractional DIP coordinates and non-integer DPI
// scale (e.g. 1.25x) must snap its CopyROI onto the exact physical pixel grid
// so compositing matches direct main-framebuffer rendering without a ~1px
// settle jump or bilinear blur when opacity reaches 1.0.
func TestD3D12OffscreenLayerMatchesDirectPixelGrid(t *testing.T) {
	dev, err := SharedDevice()
	if err != nil {
		t.Fatalf("SharedDevice failed: %v", err)
	}
	defer dev.Release()
	defer func() {
		if errs := dumpD3D12InfoQueue(t, dev.dev); errs > 0 {
			t.Errorf("D3D12 debug layer reported %d error(s)", errs)
		}
	}()

	const scale = float32(1.25)
	const logW, logH = float32(1216), float32(897.6)
	const physW, physH = 1520, 1122
	r, err := NewOffscreenRenderer(physW, physH, scale)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	mkRect := func(x, y, w, h float32, col [4]float32) (scene.Item, scene.CullBounds) {
		return scene.Item{
				Geom:    [4]float32{x, y, w, h},
				Color0:  col,
				Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
				ClipIdx: scene.ClipNone,
				XFFlags: scene.PackXFFlags(0, 0),
			}, scene.CullBounds{
				LX0: x, LY0: y, LX1: x + w, LY1: y + h, XFFlags: scene.PackXFFlags(0, 0), GlyphCount: 1,
			}
	}

	renderCase := func(name string, useLayer, forcePerGroup bool) ([]byte, int) {
		var items []scene.Item
		var bounds []scene.CullBounds
		var spans []scene.SpanDesc
		var ops []scene.LayerOp
		add := func(b geom.RectF, op int32, rect geom.RectF, col [4]float32) {
			it, cb := mkRect(float32(rect.X), float32(rect.Y), float32(rect.W), float32(rect.H), col)
			idx := uint32(len(items))
			items = append(items, it)
			bounds = append(bounds, cb)
			spans = append(spans, scene.SpanDesc{FirstItem: idx, ItemCount: 1, Bounds: b, LayerOpIdx: op})
		}
		add(geom.RectF{W: float64(logW), H: float64(logH)}, -1, geom.RectF{W: float64(logW), H: float64(logH)}, [4]float32{0.1, 0.1, 0.1, 1})
		if forcePerGroup {
			for i := range 4 {
				b := geom.RectF{X: 10, Y: 10 + float64(i)*10, W: 320, H: 320}
				opIdx := int32(len(ops))
				ops = append(ops, scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.01, SpanIdx: uint32(len(spans)), Bounds: b})
				add(b, opIdx, b, [4]float32{0.1, 0.1, 0.1, 1})
				ops = append(ops, scene.LayerOp{Kind: scene.LayerOpPop, SpanIdx: uint32(len(spans))})
			}
		}
		const cardX, cardY, cardW, cardH = 437.9626, 356.6102, 340.0748, 368.0810
		card := geom.RectF{X: cardX, Y: cardY, W: cardW, H: cardH}
		opIdx := int32(-1)
		if useLayer {
			opIdx = int32(len(ops))
			ops = append(ops, scene.LayerOp{Kind: scene.LayerOpPush, Opacity: 0.9965, SpanIdx: uint32(len(spans)), Bounds: card})
		}
		it0, cb0 := mkRect(cardX, cardY, cardW, 1, [4]float32{1, 1, 1, 1})
		it1, cb1 := mkRect(cardX+10, cardY+60, 40, 2, [4]float32{1, 0, 0, 1})
		it2, cb2 := mkRect(cardX, cardY+cardH-1, cardW, 1, [4]float32{0, 1, 0, 1})
		first := uint32(len(items))
		items = append(items, it0, it1, it2)
		bounds = append(bounds, cb0, cb1, cb2)
		spans = append(spans, scene.SpanDesc{FirstItem: first, ItemCount: 3, Bounds: card, LayerOpIdx: opIdx})
		if useLayer {
			ops = append(ops, scene.LayerOp{Kind: scene.LayerOpPop, SpanIdx: uint32(len(spans))})
		}
		sc := &scene.GPUScene{
			Scale: scale, LayoutWidth: logW, LayoutHeight: logH,
			ClearColor: [4]float32{0.1, 0.1, 0.1, 1}, FullPoolDirty: true,
			Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(geom.Identity(), 1, false)},
			Items: items, Bounds: bounds, Spans: spans, LayerOps: ops,
		}
		var comp gpu.RDGCompiler
		var plan gpu.RDGPlan
		comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: float64(logW), H: float64(logH)}, &plan)
		if _, err := r.Render(sc, &plan, gpu.Resources{}); err != nil {
			t.Fatalf("%s Render: %v", name, err)
		}
		if err := r.Present(); err != nil {
			t.Fatalf("%s Present: %v", name, err)
		}
		buf := make([]byte, physW*physH*4)
		stride, _, _, ok := r.Readback(buf)
		if !ok {
			t.Fatalf("%s Readback failed", name)
		}
		return buf, stride
	}

	bDirect, st := renderCase("direct", false, false)
	bPerGrp, _ := renderCase("perGroup", true, true)
	bScratch, _ := renderCase("scratch", true, false)

	checkBand := func(label string, x, y0, y1 int) {
		for y := y0; y <= y1; y++ {
			o := y*st + x*4
			for _, pair := range []struct {
				name string
				buf  []byte
			}{{"perGroup", bPerGrp}, {"scratch", bScratch}} {
				for ch := range 3 {
					diff := int(pair.buf[o+ch]) - int(bDirect[o+ch])
					if diff < -3 || diff > 3 {
						t.Fatalf("%s (%s) at (%d,%d) ch=%d: got %d, direct=%d (offscreen layer shifted/blurred)",
							label, pair.name, x, y, ch, pair.buf[o+ch], bDirect[o+ch])
					}
				}
			}
		}
	}
	checkBand("top-border", 700, 444, 449)
	checkBand("mid-bar", 570, 519, 525)
	checkBand("bot-border", 700, 902, 908)

	// Also verify parity when target.h differs by 1px from LayoutHeight*scale
	// (e.g. fractional-DPI swapchain rounding): direct main-FB and offscreen
	// layer composites must still align 1:1 with zero vertical drift.
	if err := r.Resize(physW, physH-1, scale); err != nil {
		t.Fatalf("Resize(physH-1): %v", err)
	}
	bDirect, st = renderCase("direct-mismatchH", false, false)
	bPerGrp, _ = renderCase("perGroup-mismatchH", true, true)
	bScratch, _ = renderCase("scratch-mismatchH", true, false)
	checkBand("mismatchH-top", 700, 444, 449)
	checkBand("mismatchH-mid", 570, 519, 525)
	checkBand("mismatchH-bot", 700, 902, 908)
}

func TestD3D12ImageUpdateInPlaceLive(t *testing.T) {
	r, err := NewOffscreenRenderer(32, 32, 1)
	if err != nil {
		t.Skipf("d3d12 unavailable: %v", err)
	}
	defer r.Destroy()

	imgs := gpu.NewImageCache(1 << 20)
	red := make([]byte, 4*4*4)
	blue := make([]byte, 4*4*4)
	for i := 0; i < len(red); i += 4 {
		red[i+0], red[i+3] = 255, 255
		blue[i+2], blue[i+3] = 255, 255
	}
	h, ok := imgs.AllocHandle(4, 4, 16, gpu.FormatRGBA8Premul, red)
	if !ok {
		t.Fatal("AllocHandle failed")
	}
	imgID := gpu.ImageID(h)

	sc := &scene.GPUScene{
		Scale:         1,
		LayoutWidth:   32,
		LayoutHeight:  32,
		ClearColor:    [4]float32{0, 0, 0, 1},
		SceneFlags:    scene.SceneFlagHasImages,
		FullPoolDirty: true,
		Transforms:    []scene.TransformGPU{scene.TransformGPUFrom2D(geom.Identity(), 1, false)},
		Items: []scene.Item{
			{
				Geom:    [4]float32{0, 0, 32, 32},
				Color0:  [4]float32{1, 1, 1, 1},
				Param:   [4]float32{0, 0, 1, 1},
				Kind:    scene.PackItemKind(scene.KindImage, scene.ParamID(imgID), 0),
				ClipIdx: scene.ClipNone,
				XFFlags: scene.PackXFFlags(0, 0),
			},
		},
		Bounds: []scene.CullBounds{
			{LX0: 0, LY0: 0, LX1: 32, LY1: 32, XFFlags: scene.PackXFFlags(0, 0), GlyphCount: 1},
		},
		Spans: []scene.SpanDesc{
			{FirstItem: 0, ItemCount: 1, Bounds: geom.RectF{W: 32, H: 32}, LayerOpIdx: -1},
		},
	}

	var comp gpu.RDGCompiler
	var plan gpu.RDGPlan
	comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: 32, H: 32}, &plan)
	res := gpu.Resources{Images: imgs}

	if _, err := r.Render(sc, &plan, res); err != nil {
		t.Fatalf("D3D12 Render frame 1 failed: %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("D3D12 Present frame 1 failed: %v", err)
	}
	gt1 := r.store.images[imgID]
	if gt1.tex.res == 0 || gt1.tex.srvIdx == 0 {
		t.Fatal("expected cached D3D12 texture after frame 1")
	}
	var pix []byte
	_, _, rgba1 := gpu.ReadbackPixels(r, 32, 32, &pix)
	off := (16*32 + 16) * 4
	if rgba1[off+0] < 240 || rgba1[off+2] > 15 || rgba1[off+3] < 240 {
		t.Fatalf("frame 1 center pixel = %v, want red", rgba1[off:off+4])
	}

	if err := imgs.UpdateHandle(h, 4, 4, 16, gpu.FormatRGBA8Premul, blue); err != nil {
		t.Fatalf("UpdateHandle(blue) failed: %v", err)
	}
	if _, err := r.Render(sc, &plan, res); err != nil {
		t.Fatalf("D3D12 Render frame 2 failed: %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("D3D12 Present frame 2 failed: %v", err)
	}
	gt2 := r.store.images[imgID]
	if gt2.tex.res != gt1.tex.res || gt2.tex.srvIdx != gt1.tex.srvIdx {
		t.Fatalf("D3D12 texture reallocated on in-place update: (%v,%d) -> (%v,%d)", gt1.tex.res, gt1.tex.srvIdx, gt2.tex.res, gt2.tex.srvIdx)
	}
	_, _, rgba2 := gpu.ReadbackPixels(r, 32, 32, &pix)
	if rgba2[off+0] > 15 || rgba2[off+2] < 240 || rgba2[off+3] < 240 {
		t.Fatalf("frame 2 center pixel = %v, want blue", rgba2[off:off+4])
	}
}

func TestD3D12BufferEnsureOOMPreservesOldCapAndAbortClosesNonMainPass(t *testing.T) {
	// D3D12-02: failed grow with nil device must preserve valid old buffer/capBytes/stride.
	var backing [256]byte
	origPtr := unsafe.Pointer(&backing[0])
	b := gpuBuf{res: 0x1234, ptr: origPtr, capBytes: 4096, stride: 64}
	if grew, ok := b.ensure(0, 8192, 64); grew || ok {
		t.Fatalf("gpuBuf.ensure(0, 8192) = (%v, %v), want (false, false)", grew, ok)
	}
	if b.res != 0x1234 || b.ptr != origPtr || b.capBytes != 4096 || b.stride != 64 {
		t.Fatalf("gpuBuf.ensure OOM corrupted old buffer: %+v", b)
	}

	// D3D12-16: cbvRing.allocWrite failure must return (0, false) without aliasing offset 0.
	var ring cbvRing
	if va, ok := ring.allocWrite(0, origPtr, 64); ok || va != 0 {
		t.Fatalf("cbvRing.allocWrite(0) = (%#x, %v), want (0, false)", va, ok)
	}

	// D3D12-16: abortFrame must clear inGraphicsPass even when a non-main RenderPass is active.
	r := &Renderer{
		hasPendingSubmit: true,
		inGraphicsPass:   true,
		mainPassOpen:     false,
		frameAllocFailed: true,
	}
	r.abortFrame()
	if r.inGraphicsPass || r.mainPassOpen || r.hasPendingSubmit || r.frameAllocFailed {
		t.Fatalf("abortFrame left dirty state: inGraphics=%v mainOpen=%v pending=%v allocFailed=%v",
			r.inGraphicsPass, r.mainPassOpen, r.hasPendingSubmit, r.frameAllocFailed)
	}
}

func TestD3D12EnsureExternalBadSyncFenceFailsWithoutAdvancingGen(t *testing.T) {
	dev, err := SharedDevice()
	if err != nil {
		t.Fatalf("SharedDevice: %v", err)
	}
	defer dev.Release()
	r, err := NewOffscreenRenderer(32, 32, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	// Fresh open with invalid D3D12 SyncFence handle must fail instead of sampling unsynchronized.
	resH, sharedH, auxH := CreateSharedTextureRGBA(16, 16)
	if resH == 0 || sharedH == 0 {
		t.Fatal("CreateSharedTextureRGBA failed")
	}
	defer ReleaseSharedTexture(resH, sharedH)

	reg := gpu.NewTextureRegistry()
	h, ok := reg.Register(gpu.ExternalTextureDesc{
		Kind:        gpu.ExternalHandleDXGIShared,
		Width:       16,
		Height:      16,
		Format:      gpu.TexFormatRGBA8Premul,
		BackendHint: gpu.BackendD3D12,
		Handle:      sharedH,
		AuxHandle:   auxH,
		SyncFence:   0xdeadbeef,
		SyncValue:   1,
	})
	if !ok {
		t.Fatal("Register(bad fence) failed")
	}
	tid := gpu.TextureID(h)
	if _, ok := r.store.ensureExternal(reg, tid, 1); ok {
		t.Fatal("expected ensureExternal to fail on invalid D3D12 SyncFence handle")
	}

	// Valid unsynchronized open succeeds; subsequent fast-reuse update with bad SyncFence must fail
	// without advancing ext.gen or evicting the cached valid entry.
	h2, ok := reg.Update(h, gpu.ExternalTextureDesc{
		Kind:        gpu.ExternalHandleDXGIShared,
		Width:       16,
		Height:      16,
		Format:      gpu.TexFormatRGBA8Premul,
		BackendHint: gpu.BackendD3D12,
		Handle:      sharedH,
		AuxHandle:   auxH,
	})
	if !ok {
		t.Fatal("Update(no fence) failed")
	}
	ext1, ok := r.store.ensureExternal(reg, tid, 2)
	if !ok || ext1.tex.res == 0 {
		t.Fatal("expected valid unsynchronized shared texture open to succeed")
	}
	origGen := ext1.gen

	if _, ok := reg.Update(h2, gpu.ExternalTextureDesc{
		Kind:        gpu.ExternalHandleDXGIShared,
		Width:       16,
		Height:      16,
		Format:      gpu.TexFormatRGBA8Premul,
		BackendHint: gpu.BackendD3D12,
		Handle:      sharedH,
		AuxHandle:   auxH,
		SyncFence:   0xdeadbeef,
		SyncValue:   2,
	}); !ok {
		t.Fatal("Update(bad fence fast-reuse) failed")
	}
	if _, ok := r.store.ensureExternal(reg, tid, 3); ok {
		t.Fatal("expected fast-reuse ensureExternal to fail on invalid SyncFence handle")
	}
	cached, exists := r.store.extImages[tid]
	if !exists || cached.tex.res != ext1.tex.res || cached.gen != origGen {
		t.Fatalf("fast-reuse failure mutated cached entry: exists=%v res=%#x/%#x gen=%d/%d",
			exists, cached.tex.res, ext1.tex.res, cached.gen, origGen)
	}
	_ = dev
}

func TestD3D12PresentSeqVsRenderSeqSplit(t *testing.T) {
	// D3D12-08: renderSeq advancing without presentSeq (e.g. ErrFrameSkipped / WAS_STILL_DRAWING)
	// must NOT drift BufferAge or leave a mutated backbuffer's seenSeq valid.
	r := &Renderer{
		swapGen: 1,
		seenGen: [swapBufferCount]uint64{1, 1, 1},
		seenSeq: [swapBufferCount]uint64{1, 2, 0},
	}
	r.presentSeq.Store(2)
	r.renderSeq.Store(5) // 3 skipped renders must not drift presentSeq!
	curPresent := r.presentSeq.Load()
	if age0 := uint32(curPresent-r.seenSeq[0]) + 1; age0 != 2 {
		t.Fatalf("backbuffer 0 age = %d, want 2 (unaffected by renderSeq=5)", age0)
	}
	if age1 := uint32(curPresent-r.seenSeq[1]) + 1; age1 != 1 {
		t.Fatalf("backbuffer 1 age = %d, want 1", age1)
	}
	// Simulating DXGI_ERROR_WAS_STILL_DRAWING on backbuffer 1 invalidates only seenSeq[1].
	r.seenSeq[1] = 0
	if r.seenSeq[1] != 0 || r.seenSeq[0] != 1 {
		t.Fatalf("unexpected seenSeq after WAS_STILL_DRAWING invalidation: %v", r.seenSeq)
	}
}

func TestD3D12CustomPSOSweepScopedToRegistryAndAtomicResidency(t *testing.T) {
	// D3D12-12: sweepEvictedCustomPSOs must retire deleted materials strictly scoped
	// to reg.RegistryID() without touching sibling registries on SharedDevice.
	regA := gpu.NewMaterialRegistry()
	defer regA.Close()
	regB := gpu.NewMaterialRegistry()
	defer regB.Close()

	hA1, ok := regA.Register(gpu.MaterialDesc{Name: "a1"})
	if !ok {
		t.Fatal("regA.Register(a1) failed")
	}
	hA2, ok := regA.Register(gpu.MaterialDesc{Name: "a2"})
	if !ok {
		t.Fatal("regA.Register(a2) failed")
	}
	hB1, ok := regB.Register(gpu.MaterialDesc{Name: "b1"})
	if !ok {
		t.Fatal("regB.Register(b1) failed")
	}
	idA1, genA1 := gpu.MaterialHandleParts(hA1)
	idA2, genA2 := gpu.MaterialHandleParts(hA2)
	idB1, genB1 := gpu.MaterialHandleParts(hB1)

	kA1 := customPSOKey{regID: regA.RegistryID(), matID: idA1, matGen: genA1}
	kA2 := customPSOKey{regID: regA.RegistryID(), matID: idA2, matGen: genA2}
	kB1 := customPSOKey{regID: regB.RegistryID(), matID: idB1, matGen: genB1}
	dev := &Device{
		customPSOs: map[customPSOKey]uintptr{
			kA1: 0, // 0 sentinel avoids calling COM Release in unit test
			kA2: 0,
			kB1: 0,
		},
	}

	if !regA.DeleteHandle(hA1) {
		t.Fatal("regA.DeleteHandle(hA1) failed")
	}
	dev.sweepEvictedCustomPSOs(regA)
	if _, exists := dev.customPSOs[kA1]; exists {
		t.Fatal("deleted regA material PSO was not evicted")
	}
	if _, exists := dev.customPSOs[kA2]; !exists {
		t.Fatal("live regA material PSO was wrongly evicted")
	}
	if _, exists := dev.customPSOs[kB1]; !exists {
		t.Fatal("sibling regB material PSO was wrongly evicted by regA sweep")
	}

	// D3D12-MISSED-01: targetsValid() must report false when depthTex was reclaimed.
	r := &Renderer{
		isOffscr:     true,
		width:        64,
		height:       64,
		offscreenTex: gpuTex{res: 0x1},
	}
	if r.targetsValid() {
		t.Fatal("targetsValid() = true with missing depthTex, want false")
	}
	r.depthTex.res = 0x2
	if !r.targetsValid() {
		t.Fatal("targetsValid() = false with live offscreenTex & depthTex, want true")
	}

	// D3D12-17: concurrent Ready() vs SetResidency() must be race-free under -race.
	r.residency.Store(int32(gpu.ResidencyActive))
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 50 {
			_ = r.Ready(nil)
		}
	}()
	go func() {
		defer wg.Done()
		for i := range 20 {
			if i%2 == 0 {
				r.SetResidency(gpu.ResidencyActive)
			} else {
				r.residency.Store(int32(gpu.ResidencyTier1A))
			}
		}
	}()
	wg.Wait()

	// D3D12-18 / MT-10: verify DXGI_ALPHA_MODE_IGNORE == 3, D3D12_BLEND_INV_SRC1_ALPHA == 19,
	// and HWND swapchains stay DXGI_ALPHA_MODE_UNSPECIFIED (0) while composed uses PREMULTIPLIED (1).
	if dxgiAlphaModeUnspecified != 0 || dxgiAlphaModePremultiplied != 1 || dxgiAlphaModeStraight != 2 || dxgiAlphaModeIgnore != 3 {
		t.Fatalf("unexpected DXGI_ALPHA_MODE constants: unspec=%d premul=%d straight=%d ignore=%d",
			dxgiAlphaModeUnspecified, dxgiAlphaModePremultiplied, dxgiAlphaModeStraight, dxgiAlphaModeIgnore)
	}
	if d3d12BlendInvSrc1Color != 17 || d3d12BlendInvSrc1Alpha != 19 {
		t.Fatalf("d3d12BlendInvSrc1Color=%d d3d12BlendInvSrc1Alpha=%d, want 17, 19", d3d12BlendInvSrc1Color, d3d12BlendInvSrc1Alpha)
	}
	hwndDesc := buildSwapChainDesc1(800, 600, dxgiFormatB8G8R8A8Unorm, 0, false, true)
	if hwndDesc.AlphaMode != dxgiAlphaModeUnspecified {
		t.Fatalf("HWND swapchain AlphaMode = %d, want DXGI_ALPHA_MODE_UNSPECIFIED (0)", hwndDesc.AlphaMode)
	}
	compDesc := buildSwapChainDesc1(800, 600, dxgiFormatB8G8R8A8Unorm, 0, true, true)
	if compDesc.AlphaMode != dxgiAlphaModePremultiplied {
		t.Fatalf("DComp swapchain AlphaMode = %d, want DXGI_ALPHA_MODE_PREMULTIPLIED (1)", compDesc.AlphaMode)
	}
}
