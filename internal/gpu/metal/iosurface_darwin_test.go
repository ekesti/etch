//go:build darwin

package metal

import (
	"testing"
	"unsafe"

	c0rt "ekesti.dev/c0/rt"
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"github.com/ebitengine/purego/objc"
)

func TestTextureIOSurfaceIDUniqueness(t *testing.T) {
	t.Parallel()
	dev, err := SharedDevice()
	if err != nil {
		t.Fatalf("SharedDevice: %v", err)
	}

	s1 := CreateBGRAIOSurface(32, 32)
	s2 := CreateBGRAIOSurface(32, 32)
	if s1 == 0 || s2 == 0 {
		t.Fatal("CreateBGRAIOSurface failed")
	}
	defer ReleaseIOSurface(s1)
	defer ReleaseIOSurface(s2)

	t1 := createIOSurfaceTexture2D(dev.mtlDev, mtlPixelFormatBGRA8Unorm, 32, 32, s1, 0)
	t2 := createIOSurfaceTexture2D(dev.mtlDev, mtlPixelFormatBGRA8Unorm, 32, 32, s2, 0)
	priv := createTexture2DWithSwizzle(dev.mtlDev, mtlPixelFormatBGRA8Unorm, 32, 32, mtlStorageModePrivate, mtlTextureUsageRenderTarget, 0)
	defer releaseObj(t1)
	defer releaseObj(t2)
	defer releaseObj(priv)

	id1 := textureIOSurfaceID(t1)
	id2 := textureIOSurfaceID(t2)
	want1 := uint32(c0rt.GP1(symIOSurfaceGetID, s1))
	want2 := uint32(c0rt.GP1(symIOSurfaceGetID, s2))
	if id1 == 0 || id2 == 0 || id1 == id2 {
		t.Fatalf("expected distinct non-zero IOSurfaceIDs, got id1=%d id2=%d", id1, id2)
	}
	if id1 != want1 || id2 != want2 {
		t.Fatalf("textureIOSurfaceID mismatch: got=(%d,%d) want=(%d,%d)", id1, id2, want1, want2)
	}
	if gotPriv := textureIOSurfaceID(priv); gotPriv != 0 {
		t.Fatalf("expected private texture IOSurfaceID=0, got %d", gotPriv)
	}
}

func TestIOSurfaceOddWidthAlignedAndTightReadback(t *testing.T) {
	dev, err := SharedDevice()
	if err != nil {
		t.Fatalf("SharedDevice: %v", err)
	}
	wantBGRAAlign := max(64, rawLinearTextureAlignment(dev.mtlDev, mtlPixelFormatBGRA8Unorm))
	wantRGBAAlign := max(64, rawLinearTextureAlignment(dev.mtlDev, mtlPixelFormatRGBA8Unorm))

	for _, w := range []int{1, 2, 3, 5, 7, 15, 17, 33} {
		sb := CreateBGRAIOSurface(w, 3)
		if sb == 0 {
			t.Fatalf("CreateBGRAIOSurface(%d, 3) failed", w)
		}
		bpr := ioSurfaceBytesPerRowOfPlane(sb, 0)
		if bpr < w*4 || bpr%wantBGRAAlign != 0 {
			ReleaseIOSurface(sb)
			t.Fatalf("BGRA w=%d bytesPerRow=%d not aligned to %d", w, bpr, wantBGRAAlign)
		}
		tb := createIOSurfaceTexture2D(dev.mtlDev, mtlPixelFormatBGRA8Unorm, w, 3, sb, 0)
		if tb == 0 {
			ReleaseIOSurface(sb)
			t.Fatalf("createIOSurfaceTexture2D BGRA w=%d failed", w)
		}
		releaseObj(tb)
		ReleaseIOSurface(sb)

		sr := CreateRGBAIOSurface(w, 3)
		if sr == 0 {
			t.Fatalf("CreateRGBAIOSurface(%d, 3) failed", w)
		}
		bprR := ioSurfaceBytesPerRowOfPlane(sr, 0)
		if bprR < w*4 || bprR%wantRGBAAlign != 0 {
			ReleaseIOSurface(sr)
			t.Fatalf("RGBA w=%d bytesPerRow=%d not aligned to %d", w, bprR, wantRGBAAlign)
		}
		tr := createIOSurfaceTexture2D(dev.mtlDev, mtlPixelFormatRGBA8Unorm, w, 3, sr, 0)
		if tr == 0 {
			ReleaseIOSurface(sr)
			t.Fatalf("createIOSurfaceTexture2D RGBA w=%d failed", w)
		}
		releaseObj(tr)
		ReleaseIOSurface(sr)
	}

	// Verify odd-width IOSurface offscreen renderer renders and reads back with tight w*4 stride.
	r, err := NewIOSurfaceOffscreenRenderer(dev, 3, 2, 1)
	if err != nil {
		t.Fatalf("NewIOSurfaceOffscreenRenderer(3, 2): %v", err)
	}
	defer r.Destroy()

	sc := &scene.GPUScene{
		Scale: 1, LayoutWidth: 3, LayoutHeight: 2,
		ClearColor: [4]float32{0.25, 0.5, 0.75, 1.0},
	}
	var plan gpu.RDGPlan
	var comp gpu.RDGCompiler
	comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: 3, H: 2}, &plan)
	if _, err := r.Render(sc, &plan, gpu.Resources{}); err != nil {
		t.Fatalf("Render(3x2 IOSurface): %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Present(3x2 IOSurface): %v", err)
	}
	dst := make([]byte, 3*2*4)
	stride, rw, rh, ok := r.Readback(dst)
	if !ok || stride != 12 || rw != 3 || rh != 2 {
		t.Fatalf("Readback(3x2) = (stride=%d, %dx%d, ok=%v), want (12, 3x2, true)", stride, rw, rh, ok)
	}
	for i := 0; i < len(dst); i += 4 {
		if dst[i] < 60 || dst[i] > 68 || dst[i+1] < 124 || dst[i+1] > 132 || dst[i+2] < 188 || dst[i+2] > 196 || dst[i+3] != 255 {
			t.Fatalf("pixel %d = %v, want ~(64,128,191,255)", i/4, dst[i:i+4])
		}
	}

	// Defense-in-depth: malformed external IOSurface with unaligned bytesPerRow=4 must return 0, not SIGABRT.
	var keys, vals [5]uintptr
	for i, kv := range [5]struct {
		k string
		v int32
	}{{"IOSurfaceWidth", 1}, {"IOSurfaceHeight", 1}, {"IOSurfaceBytesPerElement", 4}, {"IOSurfaceBytesPerRow", 4}, {"IOSurfacePixelFormat", 0x42475241}} {
		b := append([]byte(kv.k), 0)
		x := kv.v
		keys[i] = c0rt.GP3(symCFStringCreateWithCString, 0, uintptr(unsafe.Pointer(&b[0])), 0x0600)
		vals[i] = c0rt.GP3(symCFNumberCreate, 0, 3, uintptr(unsafe.Pointer(&x)))
	}
	dict := c0rt.GP6(symCFDictionaryCreate, 0, uintptr(unsafe.Pointer(&keys[0])), uintptr(unsafe.Pointer(&vals[0])), 5, symCFTypeDictKeyCB, symCFTypeDictValCB)
	for i := range keys {
		cfRelease(keys[i])
		cfRelease(vals[i])
	}
	if dict != 0 {
		badSurf := c0rt.GP1(symIOSurfaceCreate, dict)
		cfRelease(dict)
		if badSurf != 0 {
			defer ReleaseIOSurface(badSurf)
			if rawLinearTextureAlignment(dev.mtlDev, mtlPixelFormatBGRA8Unorm) > 4 {
				if tex := createIOSurfaceTexture2D(dev.mtlDev, mtlPixelFormatBGRA8Unorm, 1, 1, badSurf, 0); tex != 0 {
					releaseObj(tex)
					t.Fatal("expected unaligned external IOSurface (bpr=4) to be rejected with 0")
				}
			}
		}
	}
}

func TestExportRTUseCountSafetyAndResetSessionReleasesExportRTs(t *testing.T) {
	prod, err := NewOffscreenRenderer(32, 32, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer(prod): %v", err)
	}
	defer prod.Destroy()

	cons, err := NewOffscreenRenderer(32, 32, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer(cons): %v", err)
	}
	defer cons.Destroy()

	renderExport := func(w, h float64) {
		sc := &scene.GPUScene{
			Scale: 1, LayoutWidth: 32, LayoutHeight: 32,
			ClearColor: [4]float32{0.1, 0.2, 0.3, 1.0},
			Spans:      []scene.SpanDesc{{FirstItem: 0, ItemCount: 0, LayerOpIdx: 0}},
			LayerOps: []scene.LayerOp{
				{Kind: scene.LayerOpExport, SpanIdx: 0, ExportID: 1, ExportOnly: false, Bounds: geom.RectF{X: 0, Y: 0, W: w, H: h}},
			},
		}
		var plan gpu.RDGPlan
		var comp gpu.RDGCompiler
		comp.Compile(sc, prod.Caps(), scene.CullCPU, geom.RectF{W: 32, H: 32}, &plan)
		if _, err := prod.Render(sc, &plan, gpu.Resources{}); err != nil {
			t.Fatalf("prod.Render(%vx%v): %v", w, h, err)
		}
		if err := prod.Present(); err != nil {
			t.Fatalf("prod.Present(%vx%v): %v", w, h, err)
		}
	}

	// Export odd width (13x9) so METAL-01 & METAL-06 are both exercised.
	renderExport(13, 9)
	desc, ok := prod.ExportPassTexture(1)
	if !ok || desc.Kind != gpu.ExternalHandleIOSurface || desc.Handle == 0 {
		t.Fatalf("ExportPassTexture(1) failed: ok=%v desc=%+v", ok, desc)
	}
	surf1 := desc.Handle
	if IOSurfaceInUse(surf1) {
		t.Fatal("freshly exported IOSurface should not report InUse before any consumer imports it")
	}

	// Consumer imports surf1, bumping IOSurfaceUseCount from 0 -> 1.
	texReg := gpu.NewTextureRegistry()
	h, ok := texReg.Register(desc)
	if !ok {
		t.Fatal("Register(desc) failed")
	}
	texID, _ := gpu.TextureHandleParts(h)
	ext, ok := cons.store.ensureExternal(texReg, texID, 1)
	if !ok || ext.tex == 0 {
		t.Fatal("consumer ensureExternal failed")
	}
	if !IOSurfaceInUse(surf1) {
		t.Fatal("expected IOSurfaceInUse == true while consumer holds imported IOSurface")
	}

	// Resize producer's exportRT to 19x11 and pump >maxInFlight frames so retiredCFRefs drains surf1.
	renderExport(19, 11)
	for range maxInFlight + 1 {
		renderExport(19, 11)
	}
	if !IOSurfaceInUse(surf1) {
		t.Fatal("producer exportRT resize underflowed consumer's IOSurface use count")
	}

	// ResetSession must release exportRTs without zeroing monotonic counters (MT-15).
	prevEventVal := prod.eventVal.Load()
	prevFrameSeq := prod.frameSeq.Load()
	prod.ResetSession()
	if len(prod.exportRTs) != 0 {
		t.Fatalf("ResetSession leaked %d exportRT entries", len(prod.exportRTs))
	}
	if prod.eventVal.Load() < prevEventVal || prod.frameSeq.Load() < prevFrameSeq {
		t.Fatalf("ResetSession zeroed monotonic counters: eventVal=%d<%d frameSeq=%d<%d", prod.eventVal.Load(), prevEventVal, prod.frameSeq.Load(), prevFrameSeq)
	}
}

func TestSharedEventRetainedAcrossProducerDestroyAndForeignBackendGuard(t *testing.T) {
	prod, err := NewOffscreenRenderer(16, 16, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer(prod): %v", err)
	}
	cons, err := NewOffscreenRenderer(16, 16, 1)
	if err != nil {
		prod.Destroy()
		t.Fatalf("NewOffscreenRenderer(cons): %v", err)
	}
	defer cons.Destroy()

	// Producer exports a layer carrying producer's MTLSharedEvent.
	scProd := &scene.GPUScene{
		Scale: 1, LayoutWidth: 16, LayoutHeight: 16,
		ClearColor: [4]float32{0.2, 0.8, 0.4, 1},
		Spans:      []scene.SpanDesc{{FirstItem: 0, ItemCount: 0, LayerOpIdx: 0}},
		LayerOps:   []scene.LayerOp{{Kind: scene.LayerOpExport, SpanIdx: 0, ExportID: 1, Bounds: geom.RectF{W: 11, H: 7}}},
	}
	var comp gpu.RDGCompiler
	var planProd gpu.RDGPlan
	comp.Compile(scProd, prod.Caps(), scene.CullCPU, geom.RectF{W: 16, H: 16}, &planProd)
	if _, err := prod.Render(scProd, &planProd, gpu.Resources{}); err != nil {
		t.Fatalf("prod.Render: %v", err)
	}
	if err := prod.Present(); err != nil {
		t.Fatalf("prod.Present: %v", err)
	}
	desc, ok := prod.ExportPassTexture(1)
	if !ok || desc.SyncFence == 0 || desc.BackendHint != gpu.BackendMetal {
		t.Fatalf("ExportPassTexture unexpected: ok=%v desc=%+v", ok, desc)
	}

	reg := gpu.NewTextureRegistry()
	h, ok := reg.Register(desc)
	if !ok {
		t.Fatal("Register failed")
	}
	texID, _ := gpu.TextureHandleParts(h)

	// Consumer binds the exported texture, then producer is Destroyed immediately!
	scCons := &scene.GPUScene{
		Scale: 1, LayoutWidth: 16, LayoutHeight: 16,
		Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
		Items: []scene.Item{{
			Kind:    scene.PackItemKind(scene.KindImage, scene.ParamID(texID), 0),
			XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex),
			ClipIdx: scene.ClipNone,
			Geom:    [4]float32{0, 0, 11, 7},
			Param:   [4]float32{0, 0, 1, 1},
			Color0:  [4]float32{1, 1, 1, 1},
		}},
		Bounds: []scene.CullBounds{{LX0: 0, LY0: 0, LX1: 11, LY1: 7, XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex), GlyphCount: 1}},
		Spans:  []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1}},
	}
	var planCons gpu.RDGPlan
	comp.Compile(scCons, cons.Caps(), scene.CullCPU, geom.RectF{W: 16, H: 16}, &planCons)
	if _, err := cons.Render(scCons, &planCons, gpu.Resources{Textures: reg}); err != nil {
		t.Fatalf("cons.Render(1): %v", err)
	}
	if err := cons.Present(); err != nil {
		t.Fatalf("cons.Present(1): %v", err)
	}

	// Destroy producer while consumer still caches extImages[texID] with retained syncEvent.
	prod.Destroy()

	// Consumer renders again referencing the cached extImages entry -> must NOT UAF.
	if _, err := cons.Render(scCons, &planCons, gpu.Resources{Textures: reg}); err != nil {
		t.Fatalf("cons.Render(2 after prod.Destroy): %v", err)
	}
	if err := cons.Present(); err != nil {
		t.Fatalf("cons.Present(2 after prod.Destroy): %v", err)
	}

	// Foreign BackendHint or SoftwareBuffer with bogus SyncFence must NOT be treated as an ObjC id.
	hSw, ok := reg.Register(gpu.ExternalTextureDesc{
		Kind:        gpu.ExternalHandleSoftwareBuffer,
		Width:       2,
		Height:      2,
		Format:      gpu.TexFormatRGBA8Premul,
		BackendHint: gpu.BackendVulkan,
		SyncFence:   0xdeadbeef,
		SyncValue:   42,
		CPUPixels:   make([]byte, 2*2*4),
	})
	if !ok {
		t.Fatal("Register(sw) failed")
	}
	swID, _ := gpu.TextureHandleParts(hSw)
	extSw, ok := cons.store.ensureExternal(reg, swID, 3)
	if !ok || extSw.tex == 0 || extSw.syncEvent != 0 || extSw.syncValue != 0 {
		t.Fatalf("expected foreign SyncFence ignored: ok=%v ext=%+v", ok, extSw)
	}
}

func TestPassDescriptorDetachAndUnsetLoadActionSentinel(t *testing.T) {
	r, err := NewOffscreenRenderer(32, 32, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	if r.mainColorLoad != unsetLoadAction || r.mainDepthLoad != unsetLoadAction || r.simpleLoad != unsetLoadAction {
		t.Fatalf("expected unsetLoadAction sentinel at init, got color=%d depth=%d simple=%d", r.mainColorLoad, r.mainDepthLoad, r.simpleLoad)
	}

	selLoadAction := objc.RegisterName("loadAction")

	// Allocate private depth + memColorTex[0..1], then downgrade via hysteresis.
	cmd := msg0(r.dev.queue, selCommandBuffer)
	r.mainPassStore, r.tbdrForcePrivate = true, true
	r.updatePrivateStorageHysteresis(2)
	re := r.beginMainRenderPass(cmd, r.offscreenTex, 32, 32, mtlLoadActionClear, [4]float32{}, mtlLoadActionClear, 2)
	msg0(re, selEndEncoding)
	msg0(cmd, selCommit)
	msg0(cmd, selWaitUntilCompleted)

	if msg0(r.mainDepthAtt, selTexture) == 0 || msg0(r.memColorAtt[0], selTexture) == 0 || msg0(r.memColorAtt[1], selTexture) == 0 {
		t.Fatal("expected depth and memColorAtt[0..1] attached before hysteresis downgrade")
	}

	r.mainPassStore, r.tbdrForcePrivate = false, false
	for range privateDowngradeFrames {
		r.updatePrivateStorageHysteresis(0)
	}
	if msg0(r.mainDepthAtt, selTexture) != 0 {
		t.Fatal("expected mainDepthAtt texture detached on hysteresis downgrade")
	}
	for i := range 4 {
		if msg0(r.memColorAtt[i], selTexture) != 0 {
			t.Fatalf("expected memColorAtt[%d] texture detached on hysteresis downgrade", i)
		}
	}

	// Verify beginSimplePass with DontCare after Clear + clearPassDescriptorTextures(false) updates ObjC loadAction.
	cmd2 := msg0(r.dev.queue, selCommandBuffer)
	sre1 := r.beginSimplePass(cmd2, r.offscreenTex, 32, 32, mtlLoadActionClear)
	msg0(sre1, selEndEncoding)
	if got := uint64(msg0(r.simpleColorAtt, selLoadAction)); got != mtlLoadActionClear {
		t.Fatalf("simpleColorAtt loadAction after Clear = %d, want %d", got, mtlLoadActionClear)
	}
	r.clearPassDescriptorTextures(false)
	sre2 := r.beginSimplePass(cmd2, r.offscreenTex, 32, 32, mtlLoadActionDontCare)
	msg0(sre2, selEndEncoding)
	if got := uint64(msg0(r.simpleColorAtt, selLoadAction)); got != mtlLoadActionDontCare {
		t.Fatalf("simpleColorAtt loadAction after clearPassDescriptorTextures + DontCare = %d, want %d", got, mtlLoadActionDontCare)
	}
	msg0(cmd2, selCommit)
	msg0(cmd2, selWaitUntilCompleted)
}

func TestEnsurePSOSetErrorClearsActiveCmd(t *testing.T) {
	dev, err := NewDevice()
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	defer dev.Close()
	r, err := newOffscreenMode(dev, 16, 16, 1, false)
	if err != nil {
		t.Fatalf("newOffscreenMode: %v", err)
	}
	defer r.Destroy()

	// Force ensurePSOSet to return an error cleanly via missing shader function lookup.
	dev.psoMu.Lock()
	savedLib := dev.library
	dev.library = 0
	clear(dev.funcs)
	clear(dev.psoSets)
	dev.psoMu.Unlock()
	defer func() {
		dev.psoMu.Lock()
		dev.library = savedLib
		dev.psoMu.Unlock()
	}()

	sc := &scene.GPUScene{Scale: 1, LayoutWidth: 16, LayoutHeight: 16}
	var plan gpu.RDGPlan
	var comp gpu.RDGCompiler
	comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: 16, H: 16}, &plan)
	if _, err := r.Render(sc, &plan, gpu.Resources{}); err == nil {
		t.Fatal("expected Render error when shader library lookup fails")
	}
	if r.store.activeCmd != 0 {
		t.Fatalf("expected r.store.activeCmd == 0 after ensurePSOSet error, got %v", r.store.activeCmd)
	}
}

func TestMetalRenderGenAndResetSessionAbortsUncommittedExport(t *testing.T) {
	r, err := NewOffscreenRenderer(32, 32, 1)
	if err != nil {
		t.Fatalf("NewOffscreenRenderer: %v", err)
	}
	defer r.Destroy()

	sc := &scene.GPUScene{
		Scale: 1, LayoutWidth: 32, LayoutHeight: 32,
		ClearColor: [4]float32{0.2, 0.4, 0.6, 1.0},
		Spans:      []scene.SpanDesc{{FirstItem: 0, ItemCount: 0, LayerOpIdx: 0}},
		LayerOps: []scene.LayerOp{
			{Kind: scene.LayerOpExport, SpanIdx: 0, ExportID: 1, Bounds: geom.RectF{X: 0, Y: 0, W: 16, H: 16}},
		},
	}
	var comp gpu.RDGCompiler
	var plan gpu.RDGPlan
	comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: 32, H: 32}, &plan)

	// Frame 1: Render() must mark renderGen odd and keep ert.signalVal staged (0) until Present().
	if _, err := r.Render(sc, &plan, gpu.Resources{}); err != nil {
		t.Fatalf("Render(1): %v", err)
	}
	genMid, _, _, aliveMid := r.FrameFenceState()
	if !aliveMid || genMid&1 == 0 {
		t.Fatalf("FrameFenceState during uncommitted Render = (gen=%d, alive=%v), want odd gen & alive", genMid, aliveMid)
	}
	if descBefore, ok := r.ExportPassTexture(1); !ok || descBefore.SyncValue != 0 {
		t.Fatalf("expected ert.signalVal == 0 before Present commit, got ok=%v desc=%+v", ok, descBefore)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Present(1): %v", err)
	}
	genAfter, sub1, _, _ := r.FrameFenceState()
	if genAfter&1 != 0 || sub1 == 0 {
		t.Fatalf("FrameFenceState after Present(1) = (gen=%d, sub=%d), want even gen & sub>0", genAfter, sub1)
	}
	desc1, ok := r.ExportPassTexture(1)
	if !ok || desc1.SyncValue == 0 {
		t.Fatalf("expected non-zero SyncValue after Present(1), got ok=%v desc=%+v", ok, desc1)
	}

	// Frame 2: Render() without Present(), then ResetSession() must abort uncommitted curCmd
	// without advancing ert.signalVal or zeroing monotonic counters.
	prevEv := r.eventVal.Load()
	prevSeq := r.frameSeq.Load()
	if _, err := r.Render(sc, &plan, gpu.Resources{}); err != nil {
		t.Fatalf("Render(2): %v", err)
	}
	r.ResetSession()
	genReset, _, _, aliveReset := r.FrameFenceState()
	if !aliveReset || genReset&1 != 0 {
		t.Fatalf("FrameFenceState after ResetSession = (gen=%d, alive=%v), want even gen & alive", genReset, aliveReset)
	}
	if r.curCmd != 0 || len(r.pendingExportIDs) != 0 || len(r.exportRTs) != 0 {
		t.Fatalf("ResetSession left dirty state: curCmd=%#x pendingExports=%d exportRTs=%d", r.curCmd, len(r.pendingExportIDs), len(r.exportRTs))
	}
	if r.eventVal.Load() < prevEv || r.frameSeq.Load() < prevSeq {
		t.Fatalf("ResetSession regressed monotonic counters: eventVal=%d<%d frameSeq=%d<%d", r.eventVal.Load(), prevEv, r.frameSeq.Load(), prevSeq)
	}

	// Frame 3 after ResetSession must succeed cleanly with strictly higher SyncValue.
	if _, err := r.Render(sc, &plan, gpu.Resources{}); err != nil {
		t.Fatalf("Render(3 after ResetSession): %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Present(3 after ResetSession): %v", err)
	}
	desc3, ok := r.ExportPassTexture(1)
	if !ok || desc3.SyncValue <= desc1.SyncValue {
		t.Fatalf("expected strictly increasing SyncValue after ResetSession, got %d <= %d", desc3.SyncValue, desc1.SyncValue)
	}
}
