//go:build linux && !android && (amd64 || arm64)

package vulkan

import (
	"os"
	"runtime"
	"testing"
	"unsafe"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"golang.org/x/sys/unix"
)

const (
	vkStructureTypeExportMemoryAllocateInfo = 1000072002
	vkStructureTypeMemoryGetFdInfoKHR       = 1000074002
)

type vkExportMemoryAllocateInfo struct {
	SType       uint32
	_           uint32
	PNext       uintptr
	HandleTypes uint32
	_           uint32
}

type vkMemoryGetFdInfoKHR struct {
	SType      uint32
	_          uint32
	PNext      uintptr
	Memory     vkDeviceMemory
	HandleType uint32
	_          uint32
}

// allocExportedDMABuf allocates a host-visible linear DMA-BUF backed by Vulkan
// VK_KHR_external_memory_fd (DMA_BUF_BIT_EXT) and copies payload into it.
func allocExportedDMABuf(dev *Device, payload []byte) (int, func(), bool) {
	fnGetMemFd := deviceProc(dev.dev, dev.inst, "vkGetMemoryFdKHR\x00")
	if fnGetMemFd == 0 {
		return -1, nil, false
	}
	const align64K = 65536
	allocSize := (uint64(len(payload)) + align64K - 1) &^ (align64K - 1)
	if allocSize == 0 {
		allocSize = align64K
	}
	memIdx, _, ok := dev.findMemoryType(^uint32(0), vkMemoryPropertyHostVisibleBit|vkMemoryPropertyHostCoherentBit, 0)
	if !ok {
		return -1, nil, false
	}
	expInfo := vkExportMemoryAllocateInfo{
		SType:       vkStructureTypeExportMemoryAllocateInfo,
		HandleTypes: vkExternalMemoryHandleTypeDmaBufBit,
	}
	mem := dev.allocMem(allocSize, memIdx, uintptr(unsafe.Pointer(&expInfo)))
	runtime.KeepAlive(&expInfo)
	if mem == 0 {
		return -1, nil, false
	}
	var ptr unsafe.Pointer
	if vkCall6(dev.dp.mapMemory, dev.dev, uintptr(mem), 0, uintptr(allocSize), 0, uintptr(unsafe.Pointer(&ptr))) != vkSuccess || ptr == nil {
		dev.destroyHandles(dev.dp.freeMemory, mem)
		return -1, nil, false
	}
	copy(unsafe.Slice((*byte)(ptr), len(payload)), payload)
	vkCall2NoPtr(dev.dp.unmapMemory, dev.dev, uintptr(mem))

	getInfo := vkMemoryGetFdInfoKHR{
		SType:      vkStructureTypeMemoryGetFdInfoKHR,
		Memory:     mem,
		HandleType: vkExternalMemoryHandleTypeDmaBufBit,
	}
	var fd int32 = -1
	res := vkCall3(fnGetMemFd, dev.dev, uintptr(unsafe.Pointer(&getInfo)), uintptr(unsafe.Pointer(&fd)))
	runtime.KeepAlive(&getInfo)
	if res != vkSuccess || fd < 0 {
		dev.destroyHandles(dev.dp.freeMemory, mem)
		return -1, nil, false
	}
	cleanup := func() {
		_ = unix.Close(int(fd))
		dev.destroyHandles(dev.dp.freeMemory, mem)
	}
	return int(fd), cleanup, true
}

func countOpenFDs(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatalf("ReadDir(/proc/self/fd): %v", err)
	}
	return len(entries)
}

func renderExternalTexAndSampleCenter(t *testing.T, dev *Device, desc gpu.ExternalTextureDesc) [4]byte {
	t.Helper()
	const W, H = 64, 64
	r, err := newRenderer(dev, nil, true, W, H, 1)
	if err != nil {
		t.Fatalf("newRenderer: %v", err)
	}
	defer r.Destroy()

	texReg := gpu.NewTextureRegistry()
	defer texReg.Close()
	h, ok := texReg.Register(desc)
	if !ok {
		t.Fatal("TextureRegistry.Register failed")
	}
	sc := &scene.GPUScene{
		LayoutWidth: W, LayoutHeight: H, Scale: 1,
		ClearColor: [4]float32{0, 0, 0, 1},
		SceneFlags: scene.SceneFlagHasImages,
		Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
		Items: []scene.Item{{
			Kind:    scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(h)), 0),
			XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex),
			ClipIdx: scene.ClipNone,
			Geom:    [4]float32{0, 0, W, H},
			Color0:  [4]float32{1, 1, 1, 1},
			Param:   [4]float32{0, 0, 1, 1},
		}},
		Bounds: []scene.CullBounds{{LX0: 0, LY0: 0, LX1: W, LY1: H}},
		Spans:  []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1}},
	}
	var comp gpu.RDGCompiler
	var plan gpu.RDGPlan
	comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: W, H: H}, &plan)
	if _, err := r.Render(sc, &plan, gpu.Resources{Textures: texReg}); err != nil {
		t.Fatalf("Render: %v", err)
	}
	if err := r.Present(); err != nil {
		t.Fatalf("Present: %v", err)
	}
	buf := make([]byte, W*H*4)
	if _, _, _, ok := r.Readback(buf); !ok {
		t.Fatal("Readback failed")
	}
	off := ((H/2)*W + (W / 2)) * 4
	return [4]byte{buf[off], buf[off+1], buf[off+2], buf[off+3]}
}

func assertColorNear(t *testing.T, label string, got, want [4]byte, tol int) {
	t.Helper()
	for c := range 4 {
		d := int(got[c]) - int(want[c])
		if d < 0 {
			d = -d
		}
		if d > tol {
			t.Fatalf("%s: got RGBA %v, want ~%v (tol %d)", label, got, want, tol)
		}
	}
}

func TestVulkanMultiPlaneDMABufLiveLinux(t *testing.T) {
	dev, err := NewDevice()
	if err != nil {
		t.Skipf("Vulkan device unavailable: %v", err)
	}
	defer dev.Close()
	if !dev.SupportsDMABuf() || !dev.hasDRMModifiers {
		t.Skipf("Vulkan DMA-BUF / DRM format modifiers unavailable (dmabuf=%v mod=%v)", dev.SupportsDMABuf(), dev.hasDRMModifiers)
	}

	// Probe whether this driver supports linear host-visible DMA-BUF export.
	probeFD, probeClean, ok := allocExportedDMABuf(dev, make([]byte, 4096))
	if !ok {
		t.Skip("Vulkan linear DMA-BUF export unavailable on this driver")
	}
	probeClean()
	_ = probeFD

	fdBefore := countOpenFDs(t)

	// BT.709 limited-range colors (never use green alone without checking Cb/Cr, since Cb=0,Cr=0 clamps to green!):
	const (
		// Blue: R=0, G=0, B=255 -> Y=32, Cb=240, Cr=118.
		yBlue  = byte(32)
		cbBlue = byte(240)
		crBlue = byte(118)
		// Red: R=255, G=0, B=0 -> Y=63, Cb=102, Cr=240.
		yRed  = byte(63)
		cbRed = byte(102)
		crRed = byte(240)
		// Green: R=0, G=255, B=0 -> Y=173, Cb=42, Cr=26.
		yGreen  = byte(173)
		cbGreen = byte(42)
		crGreen = byte(26)
	)

	t.Run("singlePlaneRGBA8Linear", func(t *testing.T) {
		const w, h, stride = 64, 64, 256
		pix := make([]byte, stride*h)
		for i := 0; i < len(pix); i += 4 {
			pix[i], pix[i+1], pix[i+2], pix[i+3] = 20, 40, 220, 255
		}
		fd, clean, ok := allocExportedDMABuf(dev, pix)
		if !ok {
			t.Fatal("allocExportedDMABuf failed")
		}
		defer clean()
		got := renderExternalTexAndSampleCenter(t, dev, gpu.ExternalTextureDesc{
			Kind:           gpu.ExternalHandleDMABuf,
			Width:          w,
			Height:         h,
			Format:         gpu.TexFormatRGBA8Premul,
			FD:             int32(fd),
			Strides:        [4]uint32{stride},
			Offsets:        [4]uint32{0},
			DRMModifier:    0,
			HasDRMModifier: true,
		})
		assertColorNear(t, "single-plane RGBA8 DMA-BUF", got, [4]byte{20, 40, 220, 255}, 4)
	})

	t.Run("nv12SingleFD", func(t *testing.T) {
		const (
			w, h     = 64, 64
			yStride  = 256
			uvStride = 256
			uvOff    = yStride * h // 16384
		)
		buf := make([]byte, uvOff+uvStride*(h/2))
		for row := range h {
			for col := range w {
				buf[row*yStride+col] = yRed
			}
		}
		for row := range h / 2 {
			for col := range w / 2 {
				off := uvOff + row*uvStride + col*2
				buf[off], buf[off+1] = cbRed, crRed
			}
		}
		fd, clean, ok := allocExportedDMABuf(dev, buf)
		if !ok {
			t.Fatal("allocExportedDMABuf failed")
		}
		defer clean()
		got := renderExternalTexAndSampleCenter(t, dev, gpu.ExternalTextureDesc{
			Kind:           gpu.ExternalHandleDMABuf,
			Width:          w,
			Height:         h,
			Format:         gpu.TexFormatNV12,
			ColorSpace:     gpu.YCbCrBT709,
			Range:          gpu.YCbCrRangeLimited,
			FD:             int32(fd),
			PlaneCount:     2,
			Strides:        [4]uint32{yStride, uvStride},
			Offsets:        [4]uint32{0, uvOff},
			DRMModifier:    0,
			HasDRMModifier: true,
		})
		assertColorNear(t, "NV12 single-FD DMA-BUF red", got, [4]byte{255, 0, 0, 255}, 8)
	})

	t.Run("nv12PerPlaneFDsOddDims", func(t *testing.T) {
		const (
			w, h     = 63, 47
			cw, ch   = (w + 1) / 2, (h + 1) / 2
			yStride  = 256
			uvStride = 256
		)
		yBuf := make([]byte, yStride*h)
		for row := range h {
			for col := range w {
				yBuf[row*yStride+col] = yRed
			}
		}
		uvBuf := make([]byte, uvStride*ch)
		for row := range ch {
			for col := range cw {
				uvBuf[row*uvStride+col*2] = cbRed
				uvBuf[row*uvStride+col*2+1] = crRed
			}
		}
		yFD, cleanY, ok := allocExportedDMABuf(dev, yBuf)
		if !ok {
			t.Fatal("allocExportedDMABuf Y failed")
		}
		defer cleanY()
		uvFD, cleanUV, ok := allocExportedDMABuf(dev, uvBuf)
		if !ok {
			t.Fatal("allocExportedDMABuf UV failed")
		}
		defer cleanUV()
		got := renderExternalTexAndSampleCenter(t, dev, gpu.ExternalTextureDesc{
			Kind:           gpu.ExternalHandleDMABuf,
			Width:          w,
			Height:         h,
			Format:         gpu.TexFormatNV12,
			ColorSpace:     gpu.YCbCrBT709,
			Range:          gpu.YCbCrRangeLimited,
			FD:             -1,
			HasPlaneFDs:    true,
			PlaneFDs:       [4]int32{int32(yFD), int32(uvFD), -1, -1},
			PlaneCount:     2,
			Strides:        [4]uint32{yStride, uvStride},
			Offsets:        [4]uint32{0, 0},
			DRMModifier:    0,
			HasDRMModifier: true,
		})
		assertColorNear(t, "NV12 per-plane FDs odd dims red", got, [4]byte{255, 0, 0, 255}, 8)
	})

	t.Run("i420SingleFDAndPerPlaneFDs", func(t *testing.T) {
		const (
			w, h    = 63, 47
			cw, ch  = (w + 1) / 2, (h + 1) / 2
			yStride = 256
			cStride = 256
			uOff    = yStride * 64
			vOff    = uOff + cStride*32
		)
		// Single-FD I420 blue (requires both Cb=240 and Cr=118 to be read accurately).
		single := make([]byte, vOff+cStride*32)
		for row := range h {
			for col := range w {
				single[row*yStride+col] = yBlue
			}
		}
		for row := range ch {
			for col := range cw {
				single[uOff+row*cStride+col] = cbBlue
				single[vOff+row*cStride+col] = crBlue
			}
		}
		sFD, cleanS, ok := allocExportedDMABuf(dev, single)
		if !ok {
			t.Fatal("allocExportedDMABuf I420 single failed")
		}
		defer cleanS()
		gotSingle := renderExternalTexAndSampleCenter(t, dev, gpu.ExternalTextureDesc{
			Kind:           gpu.ExternalHandleDMABuf,
			Width:          w,
			Height:         h,
			Format:         gpu.TexFormatI420,
			ColorSpace:     gpu.YCbCrBT709,
			Range:          gpu.YCbCrRangeLimited,
			FD:             int32(sFD),
			PlaneCount:     3,
			Strides:        [4]uint32{yStride, cStride, cStride},
			Offsets:        [4]uint32{0, uOff, vOff},
			DRMModifier:    0,
			HasDRMModifier: true,
		})
		assertColorNear(t, "I420 single-FD DMA-BUF blue", gotSingle, [4]byte{0, 0, 255, 255}, 8)

		// Per-plane FDs I420 red.
		yBuf := make([]byte, yStride*h)
		uBuf := make([]byte, cStride*ch)
		vBuf := make([]byte, cStride*ch)
		for i := range yBuf {
			yBuf[i] = yRed
		}
		for i := range uBuf {
			uBuf[i] = cbRed
		}
		for i := range vBuf {
			vBuf[i] = crRed
		}
		yFD, cleanY, ok := allocExportedDMABuf(dev, yBuf)
		if !ok {
			t.Fatal("allocExportedDMABuf I420 Y failed")
		}
		defer cleanY()
		uFD, cleanU, ok := allocExportedDMABuf(dev, uBuf)
		if !ok {
			t.Fatal("allocExportedDMABuf I420 U failed")
		}
		defer cleanU()
		vFD, cleanV, ok := allocExportedDMABuf(dev, vBuf)
		if !ok {
			t.Fatal("allocExportedDMABuf I420 V failed")
		}
		defer cleanV()
		gotPerPlane := renderExternalTexAndSampleCenter(t, dev, gpu.ExternalTextureDesc{
			Kind:           gpu.ExternalHandleDMABuf,
			Width:          w,
			Height:         h,
			Format:         gpu.TexFormatI420,
			ColorSpace:     gpu.YCbCrBT709,
			Range:          gpu.YCbCrRangeLimited,
			FD:             -1,
			HasPlaneFDs:    true,
			PlaneFDs:       [4]int32{int32(yFD), int32(uFD), int32(vFD), -1},
			PlaneCount:     3,
			Strides:        [4]uint32{yStride, cStride, cStride},
			Offsets:        [4]uint32{0, 0, 0},
			DRMModifier:    0,
			HasDRMModifier: true,
		})
		assertColorNear(t, "I420 per-plane FDs DMA-BUF red", gotPerPlane, [4]byte{255, 0, 0, 255}, 8)
	})

	t.Run("nv12SingleFDUnalignedOffsetAndUpdateRetire", func(t *testing.T) {
		// Real 1080p NV12 has stride=1920, offset=1920*1080=2073600 (not 4 KiB aligned: 2073600 % 4096 == 1024).
		// Test non-4K-aligned offset (256*47 = 12032, 12032 % 4096 == 3840) plus Update + Delete + retire.
		const (
			w, h     = 64, 47
			ch       = (h + 1) / 2
			yStride  = 256
			uvStride = 256
			uvOff    = yStride * h // 12032 (not 4096-aligned)
		)
		makeFrame := func(yv, cbv, crv byte) []byte {
			buf := make([]byte, uvOff+uvStride*ch)
			for row := range h {
				for col := range w {
					buf[row*yStride+col] = yv
				}
			}
			for row := range ch {
				for col := range w / 2 {
					off := uvOff + row*uvStride + col*2
					buf[off], buf[off+1] = cbv, crv
				}
			}
			return buf
		}
		fd1, clean1, ok := allocExportedDMABuf(dev, makeFrame(yGreen, cbGreen, crGreen))
		if !ok {
			t.Fatal("allocExportedDMABuf frame 1 failed")
		}
		defer clean1()
		fd2, clean2, ok := allocExportedDMABuf(dev, makeFrame(yRed, cbRed, crRed))
		if !ok {
			t.Fatal("allocExportedDMABuf frame 2 failed")
		}
		defer clean2()

		const RW, RH = 64, 64
		r, err := newRenderer(dev, nil, true, RW, RH, 1)
		if err != nil {
			t.Fatalf("newRenderer: %v", err)
		}
		defer r.Destroy()

		texReg := gpu.NewTextureRegistry()
		defer texReg.Close()
		var rel1, rel2 int
		hTex, ok := texReg.Register(gpu.ExternalTextureDesc{
			Kind: gpu.ExternalHandleDMABuf, Width: w, Height: h, Format: gpu.TexFormatNV12,
			ColorSpace: gpu.YCbCrBT709, Range: gpu.YCbCrRangeLimited,
			FD: int32(fd1), PlaneCount: 2, Strides: [4]uint32{yStride, uvStride}, Offsets: [4]uint32{0, uvOff},
			DRMModifier: 0, HasDRMModifier: true,
			OnRelease: func() { rel1++ },
		})
		if !ok {
			t.Fatal("Register frame 1 failed")
		}
		renderOne := func(th gpu.TextureHandle) [4]byte {
			sc := &scene.GPUScene{
				LayoutWidth: RW, LayoutHeight: RH, Scale: 1,
				ClearColor: [4]float32{0, 0, 0, 1},
				SceneFlags: scene.SceneFlagHasImages,
				Transforms: []scene.TransformGPU{scene.TransformGPUFrom2D(scene.IdentityTransform(), 1, false)},
				Items: []scene.Item{{
					Kind:    scene.PackItemKind(scene.KindImage, scene.ParamID(gpu.TextureID(th)), 0),
					XFFlags: scene.PackXFFlags(0, scene.FlagExternalTex), ClipIdx: scene.ClipNone,
					Geom: [4]float32{0, 0, RW, RH}, Color0: [4]float32{1, 1, 1, 1}, Param: [4]float32{0, 0, 1, 1},
				}},
				Bounds: []scene.CullBounds{{LX0: 0, LY0: 0, LX1: RW, LY1: RH}},
				Spans:  []scene.SpanDesc{{FirstItem: 0, ItemCount: 1, LayerOpIdx: -1}},
			}
			var comp gpu.RDGCompiler
			var plan gpu.RDGPlan
			comp.Compile(sc, r.Caps(), scene.CullCPU, geom.RectF{W: RW, H: RH}, &plan)
			if _, err := r.Render(sc, &plan, gpu.Resources{Textures: texReg}); err != nil {
				t.Fatalf("Render: %v", err)
			}
			if err := r.Present(); err != nil {
				t.Fatalf("Present: %v", err)
			}
			buf := make([]byte, RW*RH*4)
			if _, _, _, ok := r.Readback(buf); !ok {
				t.Fatal("Readback failed")
			}
			off := ((RH/2)*RW + (RW / 2)) * 4
			return [4]byte{buf[off], buf[off+1], buf[off+2], buf[off+3]}
		}
		assertColorNear(t, "NV12 unaligned offset frame 1 green", renderOne(hTex), [4]byte{0, 255, 0, 255}, 8)

		hTex2, ok := texReg.Update(hTex, gpu.ExternalTextureDesc{
			Kind: gpu.ExternalHandleDMABuf, Width: w, Height: h, Format: gpu.TexFormatNV12,
			ColorSpace: gpu.YCbCrBT709, Range: gpu.YCbCrRangeLimited,
			FD: int32(fd2), PlaneCount: 2, Strides: [4]uint32{yStride, uvStride}, Offsets: [4]uint32{0, uvOff},
			DRMModifier: 0, HasDRMModifier: true,
			OnRelease: func() { rel2++ },
		})
		if !ok {
			t.Fatal("Update frame 2 failed")
		}
		assertColorNear(t, "NV12 unaligned offset frame 2 red", renderOne(hTex2), [4]byte{255, 0, 0, 255}, 8)
		texReg.DeleteHandle(hTex2)
		// Render one empty frame so sweepEvicted retires all planes cleanly.
		emptySc := &scene.GPUScene{LayoutWidth: RW, LayoutHeight: RH, Scale: 1, ClearColor: [4]float32{0, 0, 0, 1}}
		var comp gpu.RDGCompiler
		var plan gpu.RDGPlan
		comp.Compile(emptySc, r.Caps(), scene.CullCPU, geom.RectF{W: RW, H: RH}, &plan)
		if _, err := r.Render(emptySc, &plan, gpu.Resources{Textures: texReg}); err != nil {
			t.Fatalf("Render empty: %v", err)
		}
		if err := r.Present(); err != nil {
			t.Fatalf("Present empty: %v", err)
		}
		r.Destroy()
		texReg.Close()
		if rel1 != 1 || rel2 != 1 {
			t.Fatalf("expected OnRelease called once per generation, got rel1=%d rel2=%d", rel1, rel2)
		}
	})

	t.Run("partialFailureNoFDLeak", func(t *testing.T) {
		yBuf := make([]byte, 256*64)
		yFD, cleanY, ok := allocExportedDMABuf(dev, yBuf)
		if !ok {
			t.Fatal("allocExportedDMABuf Y failed")
		}
		defer cleanY()
		var pipeFDs [2]int
		if err := unix.Pipe(pipeFDs[:]); err != nil {
			t.Fatalf("unix.Pipe: %v", err)
		}
		defer unix.Close(pipeFDs[0])
		defer unix.Close(pipeFDs[1])

		beforePartial := countOpenFDs(t)
		store := newUploadStore(dev)
		defer store.destroy()
		// Plane 0 is a valid DMA-BUF FD; plane 1 is a pipe FD (must fail vkGetMemoryFdPropertiesKHR / vkAllocateMemory).
		t0, t1, t2 := store.importDMABuf(gpu.ExternalTextureDesc{
			Kind:           gpu.ExternalHandleDMABuf,
			Width:          64,
			Height:         64,
			Format:         gpu.TexFormatNV12,
			HasPlaneFDs:    true,
			PlaneFDs:       [4]int32{int32(yFD), int32(pipeFDs[0]), -1, -1},
			Strides:        [4]uint32{256, 256},
			DRMModifier:    0,
			HasDRMModifier: true,
		})
		if t0.view != 0 || t1.view != 0 || t2.view != 0 {
			t.Fatalf("expected partial NV12 import with pipe plane 1 to fail, got %+v %+v %+v", t0, t1, t2)
		}
		afterPartial := countOpenFDs(t)
		if afterPartial != beforePartial {
			t.Fatalf("FD leak on partial NV12 failure: before=%d after=%d", beforePartial, afterPartial)
		}
	})

	fdAfter := countOpenFDs(t)
	if fdAfter != fdBefore {
		t.Fatalf("FD leak across live DMA-BUF tests: before=%d after=%d", fdBefore, fdAfter)
	}
}
