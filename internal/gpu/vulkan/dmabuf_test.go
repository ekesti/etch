//go:build (linux || darwin) && !android && (amd64 || arm64)

package vulkan

import (
	"testing"

	"ekesti.dev/etch/internal/gfx/gpu"
	"golang.org/x/sys/unix"
)

func TestDMABufPlaneSpecsAndModifierSelection(t *testing.T) {
	t.Run("legacySinglePlaneRGBAAndBGRA", func(t *testing.T) {
		for _, tc := range []struct {
			fmt   gpu.TextureFormat
			vkFmt uint32
		}{
			{gpu.TexFormatRGBA8Premul, vkFormatR8G8B8A8Unorm},
			{gpu.TexFormatBGRA8Premul, vkFormatB8G8R8A8Unorm},
		} {
			specs, count, ok := dmaBufPlaneSpecs(gpu.ExternalTextureDesc{
				Kind:   gpu.ExternalHandleDMABuf,
				Width:  128,
				Height: 64,
				Format: tc.fmt,
				FD:     9,
			})
			if !ok || count != 1 {
				t.Fatalf("%s: got ok=%v count=%d, want true, 1", tc.fmt, ok, count)
			}
			want := dmaBufPlaneSpec{fd: 9, w: 128, h: 64, vkFmt: tc.vkFmt, offset: 0, stride: 0}
			if specs[0] != want {
				t.Fatalf("%s: spec[0]=%+v, want %+v", tc.fmt, specs[0], want)
			}
		}
	})

	t.Run("nv12SingleFDOddDims", func(t *testing.T) {
		specs, count, ok := dmaBufPlaneSpecs(gpu.ExternalTextureDesc{
			Kind:           gpu.ExternalHandleDMABuf,
			Width:          191,
			Height:         107,
			Format:         gpu.TexFormatNV12,
			FD:             12,
			PlaneCount:     2,
			Strides:        [4]uint32{256, 256},
			Offsets:        [4]uint32{0, 256 * 107},
			DRMModifier:    0,
			HasDRMModifier: true,
		})
		if !ok || count != 2 {
			t.Fatalf("NV12 single-FD: got ok=%v count=%d, want true, 2", ok, count)
		}
		want0 := dmaBufPlaneSpec{fd: 12, w: 191, h: 107, vkFmt: vkFormatR8Unorm, offset: 0, stride: 256}
		want1 := dmaBufPlaneSpec{fd: 12, w: 96, h: 54, vkFmt: vkFormatR8G8Unorm, offset: 256 * 107, stride: 256}
		if specs[0] != want0 || specs[1] != want1 {
			t.Fatalf("NV12 specs = [%+v, %+v], want [%+v, %+v]", specs[0], specs[1], want0, want1)
		}
	})

	t.Run("i420PerPlaneFDsOddDims", func(t *testing.T) {
		specs, count, ok := dmaBufPlaneSpecs(gpu.ExternalTextureDesc{
			Kind:        gpu.ExternalHandleDMABuf,
			Width:       63,
			Height:      47,
			Format:      gpu.TexFormatI420,
			FD:          -1,
			HasPlaneFDs: true,
			PlaneFDs:    [4]int32{21, 22, 23, -1},
			PlaneCount:  3,
			Strides:     [4]uint32{64, 32, 32},
			Offsets:     [4]uint32{0, 16, 32},
		})
		if !ok || count != 3 {
			t.Fatalf("I420 per-plane FDs: got ok=%v count=%d, want true, 3", ok, count)
		}
		want := [3]dmaBufPlaneSpec{
			{fd: 21, w: 63, h: 47, vkFmt: vkFormatR8Unorm, offset: 0, stride: 64},
			{fd: 22, w: 32, h: 24, vkFmt: vkFormatR8Unorm, offset: 16, stride: 32},
			{fd: 23, w: 32, h: 24, vkFmt: vkFormatR8Unorm, offset: 32, stride: 32},
		}
		if specs != want {
			t.Fatalf("I420 specs = %+v, want %+v", specs, want)
		}
	})
}

func TestDMABufBindLayoutResolution(t *testing.T) {
	req := vkMemoryRequirements{Size: 4096, Alignment: 4096, MemoryTypeBits: 1}

	// Plane offset encoded in VkSubresourceLayout.Offset binds at 0 and allows dedicated when req.Size > offset.
	bigReq := vkMemoryRequirements{Size: 16384, Alignment: 4096, MemoryTypeBits: 1}
	if off, sz, ded, ok := resolveDMABufBindLayout(true, 12032, bigReq, true, false); !ok || off != 0 || sz != 16384 || !ded {
		t.Fatalf("planeOffInLayout valid: got (%d,%d,%v,%v), want (0,16384,true,true)", off, sz, ded, ok)
	}
	// If driver ignored VkSubresourceLayout.Offset and returned req.Size <= offset, reject cleanly.
	if _, _, _, ok := resolveDMABufBindLayout(true, 12032, req, false, false); ok {
		t.Fatal("expected planeOffInLayout with req.Size <= offset to fail")
	}
	// Offset 0 binds at 0 and allows dedicated.
	if off, sz, ded, ok := resolveDMABufBindLayout(false, 0, req, false, true); !ok || off != 0 || sz != 4096 || !ded {
		t.Fatalf("zero offset: got (%d,%d,%v,%v), want (0,4096,true,true)", off, sz, ded, ok)
	}
	// Aligned non-zero bind offset binds at offset, increases allocSize, and disables dedicated.
	if off, sz, ded, ok := resolveDMABufBindLayout(false, 8192, req, true, false); !ok || off != 8192 || sz != 12288 || ded {
		t.Fatalf("aligned bind offset: got (%d,%d,%v,%v), want (8192,12288,false,true)", off, sz, ded, ok)
	}
	// Unaligned bind offset must fail (triggering planeOffInLayout fallback when explicitMod is true).
	if _, _, _, ok := resolveDMABufBindLayout(false, 1000, req, false, false); ok {
		t.Fatal("expected unaligned bind offset to fail")
	}
	// requiresDedicated with non-zero bind offset must fail.
	if _, _, _, ok := resolveDMABufBindLayout(false, 8192, req, false, true); ok {
		t.Fatal("expected requiresDedicated with non-zero bind offset to fail")
	}
	// Overflow must fail.
	if _, _, _, ok := resolveDMABufBindLayout(false, ^uint64(0)-4095, vkMemoryRequirements{Size: 8192, Alignment: 1}, false, false); ok {
		t.Fatal("expected allocSize overflow to fail")
	}
}

func TestDMABufMultiPlaneImportPartialFailureCleanup(t *testing.T) {
	store := newUploadStore(&Device{hasDRMModifiers: true})

	t.Run("nv12Plane1FailCleansUpPlane0", func(t *testing.T) {
		var imported []dmaBufPlaneSpec
		var destroyed []vkImage
		var gotExplicit []bool
		var gotMod []uint64
		desc := gpu.ExternalTextureDesc{
			Kind:           gpu.ExternalHandleDMABuf,
			Width:          64,
			Height:         32,
			Format:         gpu.TexFormatNV12,
			FD:             10,
			Strides:        [4]uint32{64, 64},
			Offsets:        [4]uint32{0, 2048},
			DRMModifier:    0,
			HasDRMModifier: true,
		}
		t0, t1, t2 := store.importDMABufWith(desc,
			func(spec dmaBufPlaneSpec, explicitMod bool, mod uint64) vkTex {
				imported = append(imported, spec)
				gotExplicit = append(gotExplicit, explicitMod)
				gotMod = append(gotMod, mod)
				if len(imported) == 1 {
					return vkTex{img: 0x100, view: 0x101, mem: 0x102, w: spec.w, h: spec.h, fmt: spec.vkFmt, layout: vkImageLayoutGeneral, needsForeignAcquire: true}
				}
				return vkTex{} // simulate plane 1 failure
			},
			func(tx *vkTex) {
				if tx.img != 0 {
					destroyed = append(destroyed, tx.img)
				}
				*tx = vkTex{}
			},
		)
		if t0.view != 0 || t1.view != 0 || t2.view != 0 {
			t.Fatalf("expected all zero textures on NV12 plane 1 failure, got %+v %+v %+v", t0, t1, t2)
		}
		if len(imported) != 2 || !gotExplicit[0] || !gotExplicit[1] || gotMod[0] != 0 || gotMod[1] != 0 {
			t.Fatalf("unexpected import calls: imported=%+v explicit=%v mod=%v", imported, gotExplicit, gotMod)
		}
		if len(destroyed) != 1 || destroyed[0] != 0x100 {
			t.Fatalf("destroyed = %#x, want [0x100]", destroyed)
		}
	})

	t.Run("i420Plane2FailCleansUpPlanes0And1", func(t *testing.T) {
		var imported []dmaBufPlaneSpec
		var destroyed []vkImage
		desc := gpu.ExternalTextureDesc{
			Kind:        gpu.ExternalHandleDMABuf,
			Width:       32,
			Height:      16,
			Format:      gpu.TexFormatI420,
			HasPlaneFDs: true,
			PlaneFDs:    [4]int32{40, 41, 42, -1},
			Strides:     [4]uint32{32, 16, 16},
			DRMModifier: 0x0100000000000001,
		}
		t0, t1, t2 := store.importDMABufWith(desc,
			func(spec dmaBufPlaneSpec, explicitMod bool, mod uint64) vkTex {
				imported = append(imported, spec)
				if len(imported) <= 2 {
					id := uint64(len(imported) * 0x100)
					return vkTex{img: id, view: id + 1, mem: id + 2, w: spec.w, h: spec.h, fmt: spec.vkFmt}
				}
				return vkTex{} // simulate plane 2 failure
			},
			func(tx *vkTex) {
				if tx.img != 0 {
					destroyed = append(destroyed, tx.img)
				}
				*tx = vkTex{}
			},
		)
		if t0.view != 0 || t1.view != 0 || t2.view != 0 {
			t.Fatal("expected all zero textures on I420 plane 2 failure")
		}
		if len(imported) != 3 {
			t.Fatalf("expected 3 plane import attempts, got %d", len(imported))
		}
		if len(destroyed) != 2 || destroyed[0] != 0x100 || destroyed[1] != 0x200 {
			t.Fatalf("destroyed = %#x, want [0x100 0x200]", destroyed)
		}
	})

	t.Run("i420Plane1FailStopsBeforePlane2", func(t *testing.T) {
		var attempts int
		var destroyed []vkImage
		desc := gpu.ExternalTextureDesc{
			Kind:    gpu.ExternalHandleDMABuf,
			Width:   32,
			Height:  16,
			Format:  gpu.TexFormatI420,
			FD:      50,
			Strides: [4]uint32{32, 16, 16},
		}
		_, _, _ = store.importDMABufWith(desc,
			func(spec dmaBufPlaneSpec, _ bool, _ uint64) vkTex {
				attempts++
				if attempts == 1 {
					return vkTex{img: 0x300, view: 0x301, mem: 0x302}
				}
				return vkTex{}
			},
			func(tx *vkTex) {
				if tx.img != 0 {
					destroyed = append(destroyed, tx.img)
				}
				*tx = vkTex{}
			},
		)
		if attempts != 2 {
			t.Fatalf("attempts = %d, want 2 (must stop before plane 2)", attempts)
		}
		if len(destroyed) != 1 || destroyed[0] != 0x300 {
			t.Fatalf("destroyed = %#x, want [0x300]", destroyed)
		}
	})

	t.Run("i420SuccessReturnsAllThreePlanes", func(t *testing.T) {
		desc := gpu.ExternalTextureDesc{
			Kind:           gpu.ExternalHandleDMABuf,
			Width:          64,
			Height:         48,
			Format:         gpu.TexFormatI420,
			FD:             60,
			Strides:        [4]uint32{64, 32, 32},
			Offsets:        [4]uint32{0, 64 * 48, 64*48 + 32*24},
			HasDRMModifier: true,
		}
		idx := uint64(0)
		t0, t1, t2 := store.importDMABufWith(desc,
			func(spec dmaBufPlaneSpec, explicitMod bool, _ uint64) vkTex {
				idx++
				if !explicitMod {
					t.Error("expected explicitMod=true")
				}
				return vkTex{img: idx * 10, view: idx*10 + 1, mem: idx*10 + 2, w: spec.w, h: spec.h, fmt: spec.vkFmt, layout: vkImageLayoutGeneral, needsForeignAcquire: true}
			},
			func(*vkTex) { t.Fatal("unexpected destroy on success") },
		)
		if t0.img != 10 || t1.img != 20 || t2.img != 30 {
			t.Fatalf("got imgs (%d,%d,%d), want (10,20,30)", t0.img, t1.img, t2.img)
		}
		if t0.w != 64 || t0.h != 48 || t1.w != 32 || t1.h != 24 || t2.w != 32 || t2.h != 24 {
			t.Fatalf("unexpected plane dims: Y=%dx%d U=%dx%d V=%dx%d", t0.w, t0.h, t1.w, t1.h, t2.w, t2.h)
		}
	})
}

func TestDMABufMultiPlaneAcquireBarriersAndRollback(t *testing.T) {
	store := newUploadStore(&Device{qFamily: 2, hasQueueFamilyForeign: true})
	ext := gpuExtTex{
		kind:  gpu.ExternalHandleDMABuf,
		fmt:   gpu.TexFormatI420,
		tex:   vkTex{img: 0x10, view: 0x11, layout: vkImageLayoutGeneral, needsForeignAcquire: true},
		texUV: vkTex{img: 0x20, view: 0x21, layout: vkImageLayoutGeneral, needsForeignAcquire: true},
		texV:  vkTex{img: 0x30, view: 0x31, layout: vkImageLayoutGeneral, needsForeignAcquire: true},
	}
	srcQ := dmaBufAcquireQueueFamily(store.dev.hasQueueFamilyForeign)
	bars, n := store.collectDMABufAcquireBarriers(&ext, srcQ, store.dev.qFamily)
	if n != 3 {
		t.Fatalf("collectDMABufAcquireBarriers n = %d, want 3", n)
	}
	wantImgs := [3]vkImage{0x10, 0x20, 0x30}
	wantLayouts := u64(vkImageLayoutGeneral, vkImageLayoutShaderReadOnlyOptimal)
	wantQueues := u64(vkQueueFamilyForeignEXT, 2)
	for i := range 3 {
		if bars[i][8] != wantImgs[i] {
			t.Fatalf("bar[%d].image = %#x, want %#x", i, bars[i][8], wantImgs[i])
		}
		if bars[i][6] != wantLayouts {
			t.Fatalf("bar[%d] layouts = %#x, want GENERAL->SHADER_READ_ONLY_OPTIMAL (%#x)", i, bars[i][6], wantLayouts)
		}
		if bars[i][7] != wantQueues {
			t.Fatalf("bar[%d] queues = %#x, want FOREIGN->2 (%#x)", i, bars[i][7], wantQueues)
		}
	}

	// Simulate committed acquire followed by frame abort -> rollback must restore ALL 3 planes.
	ext.tex.layout, ext.tex.needsForeignAcquire = vkImageLayoutShaderReadOnlyOptimal, false
	ext.texUV.layout, ext.texUV.needsForeignAcquire = vkImageLayoutShaderReadOnlyOptimal, false
	ext.texV.layout, ext.texV.needsForeignAcquire = vkImageLayoutShaderReadOnlyOptimal, false
	store.extImages[9] = ext
	store.pendingExtAcquires = append(store.pendingExtAcquires, 9)
	store.rollbackPendingAcquires()

	got := store.extImages[9]
	for idx, plane := range [3]vkTex{got.tex, got.texUV, got.texV} {
		if !plane.needsForeignAcquire || plane.layout != vkImageLayoutGeneral {
			t.Fatalf("plane %d after rollback: needsForeignAcquire=%v layout=%d, want true & GENERAL(%d)",
				idx, plane.needsForeignAcquire, plane.layout, vkImageLayoutGeneral)
		}
	}
	// NV12 rollback must NOT mark empty texV as needing acquire.
	store.extImages[10] = gpuExtTex{
		kind:  gpu.ExternalHandleDMABuf,
		fmt:   gpu.TexFormatNV12,
		tex:   vkTex{img: 0x40, view: 0x41, layout: vkImageLayoutShaderReadOnlyOptimal},
		texUV: vkTex{img: 0x50, view: 0x51, layout: vkImageLayoutShaderReadOnlyOptimal},
	}
	store.pendingExtAcquires = append(store.pendingExtAcquires, 10)
	store.rollbackPendingAcquires()
	gotNV12 := store.extImages[10]
	if !gotNV12.tex.needsForeignAcquire || !gotNV12.texUV.needsForeignAcquire || gotNV12.texV.needsForeignAcquire {
		t.Fatalf("NV12 rollback flags = (%v,%v,%v), want (true,true,false)",
			gotNV12.tex.needsForeignAcquire, gotNV12.texUV.needsForeignAcquire, gotNV12.texV.needsForeignAcquire)
	}
}

func TestDMABufImportPlaneInvalidFDNoLeak(t *testing.T) {
	// Verify importDMABufPlane rejects negative/closed FDs and never closes caller's FD on early failure.
	var fds [2]int
	if err := unix.Pipe(fds[:]); err != nil {
		t.Fatalf("unix.Pipe: %v", err)
	}
	defer unix.Close(fds[0])
	defer unix.Close(fds[1])

	store := newUploadStore(&Device{}) // dev == 0 triggers early rejection before Vulkan calls
	if got := store.importDMABufPlane(dmaBufPlaneSpec{fd: int32(fds[0]), w: 16, h: 16, vkFmt: vkFormatR8Unorm, stride: 16}, true, 0); got.view != 0 {
		t.Fatalf("expected empty vkTex with zero VkDevice, got %+v", got)
	}
	// Caller's pipe FD must still be open and usable.
	if _, err := unix.FcntlInt(uintptr(fds[0]), unix.F_GETFD, 0); err != nil {
		t.Fatalf("caller FD closed unexpectedly: %v", err)
	}
}
