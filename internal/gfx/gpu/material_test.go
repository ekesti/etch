package gpu

import (
	"bytes"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	pubgpu "ekesti.dev/etch/gfx/gpu"
)

func TestMaterialRegistryLifecycleAndSnapshot(t *testing.T) {
	t.Parallel()
	r := NewMaterialRegistry()
	if r.Len() != 0 {
		t.Fatalf("initial Len = %d, want 0", r.Len())
	}

	var rel1, rel2 int
	m1, ok := r.Register(MaterialDesc{
		Name:            "wave-tint",
		BlendMode:       MaterialBlendPremul,
		ExpectsTextures: 4,
		ReadsBackdrop:   true,
		MSLSource:       "float4 etch_main(...) { return in.color; }",
		SPIRV:           []byte{0x03, 0x02, 0x23, 0x07},
		SoftwareFrag:    func(in CustomFragInput) [4]float32 { return in.Color },
		OnRelease:       func() { rel1++ },
	})
	if !ok || !m1.Valid() || MaterialGen(m1) != 1 {
		t.Fatalf("Register(m1) = (%+v, %v)", m1, ok)
	}

	// Empty snapshot before update.
	snap := r.Snapshot()
	if snap.WriteEpoch != 1 || len(snap.Entries) != 1 {
		t.Fatalf("Snapshot after register = %+v", snap)
	}
	e0 := snap.Entries[0]
	if e0.Name != "wave-tint" || e0.EntryPoint != "etch_main" || e0.BlendMode != "premul" ||
		e0.ExpectsTextures != 4 || !e0.ReadsBackdrop || !slices.Equal(e0.Backends, []string{"metal", "vulkan", "software"}) {
		t.Fatalf("Snapshot entry mismatch: %+v", e0)
	}

	// Update bumps generation and queues prior OnRelease in 3-frame retire ring.
	m1v2, ok := r.Update(m1, MaterialDesc{
		Name:       "wave-tint-v2",
		EntryPoint: "custom_ps",
		BlendMode:  MaterialBlendAdd,
		HLSLSource: "float4 custom_ps(EtchFrag in) { return in.color; }",
		OnRelease:  func() { rel2++ },
	})
	if !ok || MaterialID(m1v2) != MaterialID(m1) || MaterialGen(m1v2) != 2 {
		t.Fatalf("Update = (%+v, %v)", m1v2, ok)
	}
	if rel1 != 0 {
		t.Fatalf("rel1 released too early: %d", rel1)
	}
	snap = r.Snapshot()
	if snap.RetiredPending != 1 || snap.Entries[0].EntryPoint != "custom_ps" || snap.Entries[0].BlendMode != "add" {
		t.Fatalf("Snapshot after update = %+v", snap)
	}

	for i := 0; i < inFlightRetireFrames-1; i++ {
		r.AdvanceFrame()
		if rel1 != 0 {
			t.Fatalf("rel1 fired early at advance %d", i+1)
		}
	}
	r.AdvanceFrame()
	if rel1 != 1 {
		t.Fatalf("rel1 = %d, want 1 after %d frames", rel1, inFlightRetireFrames)
	}

	if !r.DeleteHandle(m1v2) || r.Len() != 0 {
		t.Fatalf("DeleteHandle failed or Len != 0")
	}
	r.Close()
	if rel2 != 1 {
		t.Fatalf("rel2 = %d, want 1 after Close", rel2)
	}
	// Register after Close invokes OnRelease immediately.
	var relClosed int
	if _, ok := r.Register(MaterialDesc{OnRelease: func() { relClosed++ }}); ok || relClosed != 1 {
		t.Fatalf("Register after Close = ok:%v relClosed:%d", ok, relClosed)
	}
}

func TestTextureRegistrySnapshot(t *testing.T) {
	t.Parallel()
	r := NewTextureRegistry()
	h, ok := r.Register(ExternalTextureDesc{
		Kind:       ExternalHandleSoftwareBuffer,
		Width:      320,
		Height:     180,
		Format:     TexFormatNV12,
		ColorSpace: YCbCrBT709,
		Range:      YCbCrRangeLimited,
	})
	if !ok || !h.Valid() {
		t.Fatalf("Register failed")
	}
	unwatch := r.Watch(TextureID(h), func() {})
	snap := r.Snapshot()
	if snap.TotalWatchers != 1 || len(snap.Entries) != 1 {
		t.Fatalf("Snapshot = %+v", snap)
	}
	ti := snap.Entries[0]
	if ti.ID != TextureID(h) || ti.Gen != 1 || !ti.HasCur || ti.Kind != "software_buffer" ||
		ti.Format != "nv12" || ti.ColorSpace != "bt709" || ti.Range != "limited" ||
		ti.BackendHint != "software" || ti.WatcherCount != 1 {
		t.Fatalf("TextureInfo mismatch: %+v", ti)
	}
	unwatch()
	snap2 := r.Snapshot()
	if snap2.TotalWatchers != 0 {
		t.Fatalf("TotalWatchers after unwatch = %d, want 0", snap2.TotalWatchers)
	}
}

func TestMaterialRegistryRejectsStaleGenHandle(t *testing.T) {
	t.Parallel()
	r := NewMaterialRegistry()
	defer r.Close()

	h1, ok := r.Register(MaterialDesc{Name: "v1"})
	if !ok || !h1.Valid() {
		t.Fatal("Register failed")
	}
	h2, ok := r.Update(h1, MaterialDesc{Name: "v2"})
	if !ok || MaterialGen(h2) == MaterialGen(h1) {
		t.Fatalf("Update failed: h1=%+v h2=%+v ok=%v", h1, h2, ok)
	}

	// Updating with stale h1 must be rejected and immediately call incoming OnRelease.
	var staleRel int
	if _, ok := r.Update(h1, MaterialDesc{Name: "stale", OnRelease: func() { staleRel++ }}); ok {
		t.Fatal("expected Update with stale MaterialHandle to fail")
	}
	if staleRel != 1 {
		t.Fatalf("staleRel = %d, want 1", staleRel)
	}
	if entry, ok := r.Get(MaterialID(h2)); !ok || entry.Desc.Name != "v2" || entry.Gen != MaterialGen(h2) {
		t.Fatalf("live slot corrupted after stale Update: %+v ok=%v", entry, ok)
	}

	// DeleteHandle with stale h1 must be rejected and leave h2 intact.
	if r.DeleteHandle(h1) {
		t.Fatal("expected DeleteHandle with stale MaterialHandle to fail")
	}
	if r.Len() != 1 {
		t.Fatalf("Len = %d, want 1 after rejected stale DeleteHandle", r.Len())
	}

	// Live h2 deletes cleanly.
	if !r.DeleteHandle(h2) || r.Len() != 0 {
		t.Fatalf("DeleteHandle(h2) failed or Len=%d", r.Len())
	}
}

func testSoftwareFragA(in CustomFragInput) [4]float32 { return [4]float32{1, 0, 0, 1} }
func testSoftwareFragB(in CustomFragInput) [4]float32 { return [4]float32{0, 1, 0, 1} }

func TestShaderAssetBridgeAndMetadata(t *testing.T) {
	t.Parallel()

	// Zero value is invalid and stays invalid even after WithSoftware.
	var zero ShaderAsset
	if zero.Valid() || zero.Name() != "" || zero.Hash() != 0 {
		t.Fatalf("zero ShaderAsset = valid:%v name:%q hash:%d", zero.Valid(), zero.Name(), zero.Hash())
	}
	if zero.WithSoftware(testSoftwareFragA).Valid() {
		t.Fatal("zero.WithSoftware must remain invalid")
	}
	if _, _, ok := ShaderAssetMaterialDesc(zero); ok {
		t.Fatal("ShaderAssetMaterialDesc(zero) must return ok=false")
	}

	// Both ShaderAsset and MaterialHandle satisfy ShaderSource.
	var _ ShaderSource = ShaderAsset{}
	var _ ShaderSource = MaterialHandle{}

	// Defensive slice cloning + metadata preservation + default entry point.
	mtl := []byte{1, 2, 3, 4}
	spv := []byte{0x03, 0x02, 0x23, 0x07}
	dxbc := []byte{'D', 'X', 'B', 'C'}
	asset := pubgpu.NewCompiledShader("brand_stamp", 0xdeadbeefcafebabe, MaterialBlendAdd, 2, true, CompiledPayload{
		MTLLib: mtl,
		MSL:    "fragment float4 _etch_custom_fs() { return float4(1); }",
		SPIRV:  spv,
		HLSL:   "float4 _etch_custom_fs() : SV_Target0 { return 1; }",
		DXBC:   dxbc,
	})
	mtl[0], spv[0], dxbc[0] = 0xFF, 0xFF, 0xFF

	if !asset.Valid() || asset.Name() != "brand_stamp" || asset.Hash() != 0xdeadbeefcafebabe ||
		asset.BlendMode() != MaterialBlendAdd || asset.ExpectsTextures() != 2 || !asset.ReadsBackdrop() {
		t.Fatalf("unexpected ShaderAsset metadata: name=%q hash=%x blend=%v tex=%d backdrop=%v",
			asset.Name(), asset.Hash(), asset.BlendMode(), asset.ExpectsTextures(), asset.ReadsBackdrop())
	}

	desc, swID, ok := ShaderAssetMaterialDesc(asset)
	if !ok || swID != 0 {
		t.Fatalf("ShaderAssetMaterialDesc(base) = swID:%v ok:%v", swID, ok)
	}
	if desc.Name != "brand_stamp" || desc.EntryPoint != "_etch_custom_fs" || desc.BlendMode != MaterialBlendAdd ||
		desc.ExpectsTextures != 2 || !desc.ReadsBackdrop || desc.SoftwareFrag != nil {
		t.Fatalf("unexpected MaterialDesc: %+v", desc)
	}
	if !bytes.Equal(desc.MTLLib, []byte{1, 2, 3, 4}) || !bytes.Equal(desc.SPIRV, []byte{0x03, 0x02, 0x23, 0x07}) || !bytes.Equal(desc.DXIL, []byte{'D', 'X', 'B', 'C'}) {
		t.Fatalf("payload slices were not defensively cloned: mtl=%v spv=%v dxil=%v", desc.MTLLib, desc.SPIRV, desc.DXIL)
	}

	// WithSoftware attaches fallback and yields stable identity for same function,
	// distinct identity for different functions, and clears cleanly on nil.
	a1 := asset.WithSoftware(testSoftwareFragA)
	a2 := asset.WithSoftware(testSoftwareFragA)
	b1 := asset.WithSoftware(testSoftwareFragB)
	cleared := a1.WithSoftware(nil)

	dA1, idA1, okA1 := ShaderAssetMaterialDesc(a1)
	_, idA2, okA2 := ShaderAssetMaterialDesc(a2)
	_, idB1, okB1 := ShaderAssetMaterialDesc(b1)
	dClr, idClr, okClr := ShaderAssetMaterialDesc(cleared)
	if !okA1 || !okA2 || !okB1 || !okClr {
		t.Fatal("ShaderAssetMaterialDesc failed on WithSoftware variants")
	}
	if idA1 == 0 || idA1 != idA2 {
		t.Fatalf("expected non-zero stable swID for same function, got idA1=%x idA2=%x", idA1, idA2)
	}
	if idB1 == 0 || idB1 == idA1 {
		t.Fatalf("expected distinct swID for different function, got idA1=%x idB1=%x", idA1, idB1)
	}
	if idClr != 0 || dClr.SoftwareFrag != nil {
		t.Fatalf("expected WithSoftware(nil) to clear fallback, got id=%x fn=%v", idClr, dClr.SoftwareFrag != nil)
	}
	if dA1.SoftwareFrag == nil || dA1.SoftwareFrag(CustomFragInput{}) != ([4]float32{1, 0, 0, 1}) {
		t.Fatalf("unexpected SoftwareFrag output from a1")
	}

	// Auto-computed fallback hash when hash == 0.
	autoHash := pubgpu.NewCompiledShader("auto_hash", 0, MaterialBlendPremul, 0, false, CompiledPayload{})
	if !autoHash.Valid() || autoHash.Hash() == 0 {
		t.Fatalf("expected valid auto-hashed ShaderAsset, got valid=%v hash=%x", autoHash.Valid(), autoHash.Hash())
	}
}

func TestMaterialRegistryFlushRetiredConcurrentAndReentrant(t *testing.T) {
	t.Parallel()
	r := NewMaterialRegistry()
	defer r.Close()

	var releases atomic.Int64
	var reentrant atomic.Bool
	h, ok := r.Register(MaterialDesc{
		Name: "m0",
		OnRelease: func() {
			releases.Add(1)
			if reentrant.CompareAndSwap(false, true) {
				r.FlushRetired()
				r.AdvanceFrame()
			}
		},
	})
	if !ok {
		t.Fatal("Register failed")
	}

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		cur := h
		for range 60 {
			next, ok := r.Update(cur, MaterialDesc{
				Name:      "m",
				OnRelease: func() { releases.Add(1) },
			})
			if ok {
				cur = next
			}
		}
	}()
	for range 2 {
		go func() {
			defer wg.Done()
			for range 80 {
				r.AdvanceFrame()
				r.FlushRetired()
			}
		}()
	}
	wg.Wait()
	r.Close()
	if got := releases.Load(); got != 61 {
		t.Fatalf("expected all 61 MaterialDesc OnRelease callbacks, got %d", got)
	}
}
