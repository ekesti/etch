//go:build (linux || darwin) && !android && (amd64 || arm64)

package vulkan

import (
	"image"
	"runtime"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"golang.org/x/sys/unix"
)

type (
	vkTex struct {
		img, view, mem, gen, ver, lastUsed, byteSize uint64
		poolAlloc                                    vkImagePoolAlloc
		w, h, bpp                                    int
		validW, validH                               int
		frameSeq                                     uint64
		fmt, layout, usage                           uint32
		dirtyTransfer, unowned, needsForeignAcquire  bool
	}
	gpuExtTex struct {
		kind              gpu.ExternalHandleKind
		tex, texUV, texV  vkTex
		w, h              int
		fmt               gpu.TextureFormat
		cs                gpu.YCbCrColorSpace
		rng               gpu.YCbCrRange
		gen               uint32
		lastUsed, syncVal uint64
		srcAuxHandle      uintptr
		syncSem           vkSemaphore
	}
	retiredTexRec struct {
		tex       vkTex
		retireVal uint64
	}
	retiredBufRec struct {
		buf       vkBufferMem
		retireVal uint64
	}
	vkUploadStore struct {
		dev                         *Device
		activeCmd                   vkCommandBuffer
		whiteTex, zeroTex           vkTex
		stageBuf                    [maxInFlight]vkBufferMem
		retiredTexs                 []retiredTexRec
		retiredBufs                 []retiredBufRec
		dirtyTransfers              []*vkTex
		pendingExtAcquires          []uint16
		curRetireVal                uint64
		texTimeline                 uint64
		stageOff, lastImgEvict      uint64
		lastExtEvict, frameUploaded uint64
		viewGen                     uint64
		stageSlot                   int
		frameCopies                 uint32
		atlasPages                  [3][maxTrackedAtlasPages]vkTex
		images                      map[uint16]vkTex
		extImages                   map[uint16]gpuExtTex
		scImgBar                    vkImageMemoryBarrier2
		scDep                       vkDependencyInfo
		scBic                       vkBufferImageCopy
	}
)

func (d *Device) newImageView(img vkImage, vkFmt, aspect uint32) (vkImageView, bool) {
	ivci := vkImageViewCreateInfo{vkStructureTypeImageViewCreateInfo, 0, 0, img, u64(vkImageViewType2D, vkFmt), 0, 0, u64(aspect, 0), u64(1, 0), 1}
	var vw vkImageView
	return vw, vkCall4(d.dp.createImageView, d.dev, uintptr(unsafe.Pointer(&ivci)), 0, uintptr(unsafe.Pointer(&vw))) == vkSuccess && vw != 0
}

func (d *Device) createTexture2D(w, h, vkFmt, usage uint32, _ vkComponentMapping) (vkTex, bool) {
	return d.createTexture2DMem(w, h, vkFmt, usage, vkMemoryPropertyDeviceLocalBit, 0, true)
}

func (d *Device) createTexture2DMem(w, h, vkFmt, usage, reqMem, prefMem uint32, allowPool bool) (vkTex, bool) {
	if maxDim := d.pdProps.Limits.MaxImageDimension2D; maxDim > 0 && (w > maxDim || h > maxDim) {
		return vkTex{}, false
	}
	t := vkTex{w: int(max(w, 1)), h: int(max(h, 1)), fmt: vkFmt, usage: usage}
	ici := vkImageCreateInfo{vkStructureTypeImageCreateInfo, 0, u64(0, vkImageType2D), u64(vkFmt, uint32(t.w)), u64(uint32(t.h), 1), u64(1, 1), u64(vkSampleCount1Bit, vkImageTilingOptimal), u64(usage, 0)}
	if vkCall4(d.dp.createImage, d.dev, uintptr(unsafe.Pointer(&ici)), 0, uintptr(unsafe.Pointer(&t.img))) != vkSuccess || t.img == 0 {
		return vkTex{}, false
	}
	var req vkMemoryRequirements
	vkCall3(d.dp.getImageMemoryReqs, d.dev, uintptr(t.img), uintptr(unsafe.Pointer(&req)))
	memIdx, _, ok := d.findMemoryType(req.MemoryTypeBits, reqMem, prefMem)
	if !ok {
		memIdx, _, ok = d.findMemoryType(req.MemoryTypeBits, vkMemoryPropertyDeviceLocalBit, 0)
	}
	if !ok {
		memIdx, _, ok = d.findMemoryType(req.MemoryTypeBits, 0, 0)
	}
	var bindOff uint64
	if ok && allowPool && req.Size <= vkImagePoolMaxSuballoc {
		if pa, pok := d.imgPool.alloc(d, req, memIdx, false); pok {
			t.poolAlloc, t.mem, bindOff = pa, pa.mem, pa.offset
		}
	}
	if ok && t.mem == 0 {
		t.mem = d.allocMem(req.Size, memIdx, 0)
	}
	aspect := uint32(vkImageAspectColorBit)
	if vkFmt == vkFormatD32Sfloat || vkFmt == vkFormatD32SfloatS8Uint || vkFmt == vkFormatD24UnormS8Uint {
		aspect = vkImageAspectDepthBit
	}
	var vwOK bool
	if t.mem != 0 && vkCall4(d.dp.bindImageMemory, d.dev, uintptr(t.img), uintptr(t.mem), uintptr(bindOff)) == vkSuccess {
		t.view, vwOK = d.newImageView(t.img, vkFmt, aspect)
	}
	if !vwOK {
		d.destroyTexture(&t)
		return vkTex{}, false
	}
	t.byteSize = req.Size
	return t, true
}

func (d *Device) destroyTexture(t *vkTex) {
	if d == nil || d.dev == 0 || t == nil {
		return
	}
	d.destroyHandles(d.dp.destroyImageView, t.view)
	if !t.unowned {
		d.destroyHandles(d.dp.destroyImage, t.img)
		if t.poolAlloc.pooled {
			d.imgPool.free(d, t.poolAlloc)
		} else {
			d.destroyHandles(d.dp.freeMemory, t.mem)
		}
	}
	*t = vkTex{}
}

func cmdImageBarrier2With(b *vkImageMemoryBarrier2, dep *vkDependencyInfo, d *Device, cmd vkCommandBuffer, img vkImage, aspect vkFlags, oldLayout, newLayout uint32, srcStage, srcAccess, dstStage, dstAccess vkFlags64) {
	cmdImageBarrier2QueuesWith(b, dep, d, cmd, img, aspect, oldLayout, newLayout, vkQueueFamilyIgnored, vkQueueFamilyIgnored, srcStage, srcAccess, dstStage, dstAccess)
}

func cmdImageBarrier2QueuesWith(b *vkImageMemoryBarrier2, dep *vkDependencyInfo, d *Device, cmd vkCommandBuffer, img vkImage, aspect vkFlags, oldLayout, newLayout, srcQ, dstQ uint32, srcStage, srcAccess, dstStage, dstAccess vkFlags64) {
	if img != 0 {
		*b = vkImageMemoryBarrier2{vkStructureTypeImageMemoryBarrier2, 0, srcStage, srcAccess, dstStage, dstAccess, u64(oldLayout, newLayout), u64(srcQ, dstQ), img, u64(aspect, 0), u64(1, 0), 1}
		*dep = vkDependencyInfo{vkStructureTypeDependencyInfo, 0, 0, 0, 0, 0, 1, uint64(uintptr(unsafe.Pointer(b)))}
		vkCall2(d.dp.cmdPipelineBarrier2, cmd, uintptr(unsafe.Pointer(dep)))
	}
}

func cmdMemBarrier2With(b *vkMemoryBarrier2, dep *vkDependencyInfo, d *Device, cmd vkCommandBuffer, srcStage, srcAccess, dstStage, dstAccess vkFlags64) {
	*b = vkMemoryBarrier2{vkStructureTypeMemoryBarrier2, 0, srcStage, srcAccess, dstStage, dstAccess}
	*dep = vkDependencyInfo{vkStructureTypeDependencyInfo, 0, u64(0, 1), uint64(uintptr(unsafe.Pointer(b)))}
	vkCall2(d.dp.cmdPipelineBarrier2, cmd, uintptr(unsafe.Pointer(dep)))
}

func newUploadStore(d *Device) *vkUploadStore {
	return &vkUploadStore{dev: d, images: make(map[uint16]vkTex, 32), extImages: make(map[uint16]gpuExtTex, 16)}
}

func (s *vkUploadStore) retireTexAt(retireVal uint64, ts ...vkTex) {
	if s == nil {
		return
	}
	for _, t := range ts {
		if t.img != 0 || t.view != 0 || t.mem != 0 {
			s.retiredTexs = append(s.retiredTexs, retiredTexRec{tex: t, retireVal: retireVal})
		}
	}
}

func (s *vkUploadStore) retireTex(ts ...vkTex) {
	s.retireTexAt(s.curRetireVal, ts...)
}

func (s *vkUploadStore) drainRetired(completedVal uint64, all bool) {
	if s == nil {
		return
	}
	keptT := s.retiredTexs[:0]
	for i := range s.retiredTexs {
		if all || s.retiredTexs[i].retireVal <= completedVal {
			if s.retiredTexs[i].tex.view != 0 {
				s.viewGen++
			}
			s.dev.destroyTexture(&s.retiredTexs[i].tex)
		} else {
			keptT = append(keptT, s.retiredTexs[i])
		}
	}
	s.retiredTexs = keptT
	keptB := s.retiredBufs[:0]
	for i := range s.retiredBufs {
		if all || s.retiredBufs[i].retireVal <= completedVal {
			s.retiredBufs[i].buf.destroy(s.dev)
		} else {
			keptB = append(keptB, s.retiredBufs[i])
		}
	}
	s.retiredBufs = keptB
}

func (s *vkUploadStore) beginFrame(cmd vkCommandBuffer, slotIdx int, completedVal, retireVal uint64) {
	s.drainRetired(completedVal, false)
	s.activeCmd, s.stageSlot, s.curRetireVal, s.stageOff, s.frameUploaded, s.frameCopies = cmd, slotIdx, retireVal, 0, 0, 0
	s.dirtyTransfers = s.dirtyTransfers[:0]
	s.pendingExtAcquires = s.pendingExtAcquires[:0]
}

func (s *vkUploadStore) commitPendingAcquires() {
	if s != nil {
		s.pendingExtAcquires = s.pendingExtAcquires[:0]
	}
}

func (s *vkUploadStore) rollbackPendingAcquires() {
	if s == nil || len(s.pendingExtAcquires) == 0 {
		return
	}
	for _, id := range s.pendingExtAcquires {
		if ext, ok := s.extImages[id]; ok {
			for _, t := range [3]*vkTex{&ext.tex, &ext.texUV, &ext.texV} {
				if t.img != 0 {
					t.needsForeignAcquire = true
					t.layout = vkImageLayoutGeneral
				}
			}
			s.extImages[id] = ext
		}
	}
	s.pendingExtAcquires = s.pendingExtAcquires[:0]
}

func (s *vkUploadStore) endUploads() {
	for _, t := range s.dirtyTransfers {
		if t.img != 0 && t.dirtyTransfer {
			cmdImageBarrier2With(&s.scImgBar, &s.scDep, s.dev, s.activeCmd, t.img, vkImageAspectColorBit, t.layout, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2AllTransferBit, vkAccess2TransferWriteBit, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
			t.layout, t.dirtyTransfer = vkImageLayoutShaderReadOnlyOptimal, false
		}
	}
	s.dirtyTransfers = s.dirtyTransfers[:0]
}

func (s *vkUploadStore) ensureFallbacks() (vkTex, vkTex) {
	if s.whiteTex.img == 0 {
		s.whiteTex, _ = s.uploadNewTex2D(vkFormatR8Unorm, 1, 1, []byte{0xFF}, 1, 1)
	}
	if s.zeroTex.img == 0 {
		s.zeroTex, _ = s.uploadNewTex2D(vkFormatR8G8B8A8Unorm, 1, 1, []byte{0, 0, 0, 0}, 4, 4)
	}
	return s.whiteTex, s.zeroTex
}

func (s *vkUploadStore) allocStage(size uint64) (vkBuffer, unsafe.Pointer, uint64) {
	align := max(s.dev.pdProps.Limits.OptimalBufferCopyOffsetAlignment, 16)
	off := (s.stageOff + align - 1) &^ (align - 1)
	sb := &s.stageBuf[s.stageSlot]
	if sb.buf == 0 || sb.capBytes < off+size {
		if sb.buf != 0 && off > 0 {
			s.retiredBufs = append(s.retiredBufs, retiredBufRec{buf: *sb, retireVal: s.curRetireVal})
			*sb, off = vkBufferMem{}, 0
		}
		if _, ok := sb.ensure(s.dev, max(off+size, defaultStagingBytes), vkBufferUsageTransferSrcBit, 0); !ok {
			return 0, nil, 0
		}
	}
	if sb.ptr == nil || sb.capBytes < off+size {
		return 0, nil, 0
	}
	s.stageOff = off + size
	return sb.buf, unsafe.Add(sb.ptr, off), off
}

func (s *vkUploadStore) uploadRegion(t *vkTex, x, y, w, h, stride, rowBytes int, pix []byte, trackDirty bool) bool {
	if s.activeCmd == 0 || t == nil || t.img == 0 || w <= 0 || h <= 0 || len(pix) == 0 {
		return false
	}
	tot := uint64(rowBytes * h)
	buf, ptr, off := s.allocStage(tot)
	if ptr == nil {
		return false
	}
	dst := unsafe.Slice((*byte)(ptr), tot)
	if stride == rowBytes {
		copy(dst, pix[:tot])
	} else {
		for row := range h {
			copy(dst[row*rowBytes:(row+1)*rowBytes], pix[row*stride:row*stride+rowBytes])
		}
	}
	if t.layout != vkImageLayoutTransferDstOptimal {
		srcSt, srcAc := vkPipelineStage2TopOfPipeBit, vkAccess2None
		if t.layout == vkImageLayoutShaderReadOnlyOptimal {
			srcSt, srcAc = vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit
		}
		cmdImageBarrier2With(&s.scImgBar, &s.scDep, s.dev, s.activeCmd, t.img, vkImageAspectColorBit, t.layout, vkImageLayoutTransferDstOptimal, srcSt, srcAc, vkPipelineStage2AllTransferBit, vkAccess2TransferWriteBit)
		t.layout = vkImageLayoutTransferDstOptimal
	}
	s.scBic = vkBufferImageCopy{BufferOffset: off, ImageSubresource: vkImageSubresourceLayers{vkImageAspectColorBit, 0, 0, 1}, ImageOffset: vkOffset3D{int32(x), int32(y), 0}, ImageExtent: vkExtent3D{uint32(w), uint32(h), 1}}
	vkCall6(s.dev.dp.cmdCopyBufferToImage, s.activeCmd, uintptr(buf), uintptr(t.img), vkImageLayoutTransferDstOptimal, 1, uintptr(unsafe.Pointer(&s.scBic)))
	if trackDirty {
		if !t.dirtyTransfer {
			t.dirtyTransfer = true
			s.dirtyTransfers = append(s.dirtyTransfers, t)
		}
	} else {
		cmdImageBarrier2With(&s.scImgBar, &s.scDep, s.dev, s.activeCmd, t.img, vkImageAspectColorBit, t.layout, vkImageLayoutShaderReadOnlyOptimal, vkPipelineStage2AllTransferBit, vkAccess2TransferWriteBit, vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit)
		t.layout, t.dirtyTransfer = vkImageLayoutShaderReadOnlyOptimal, false
	}
	s.frameUploaded, s.frameCopies = s.frameUploaded+tot, s.frameCopies+1
	return true
}

func (s *vkUploadStore) uploadNewTex2D(vkFmt uint32, w, h int, pix []byte, stride, rowBytes int) (vkTex, bool) {
	t, ok := s.dev.createTexture2D(uint32(w), uint32(h), vkFmt, vkImageUsageSampledBit|vkImageUsageTransferDstBit, vkComponentMapping{})
	if !ok || !s.uploadRegion(&t, 0, 0, w, h, stride, rowBytes, pix, false) {
		s.dev.destroyTexture(&t)
		return vkTex{}, false
	}
	return t, true
}

func (s *vkUploadStore) clearTexZero(t *vkTex) {
	if s.activeCmd == 0 || t == nil || t.img == 0 || s.dev == nil || s.dev.dp.cmdClearColorImage == 0 {
		return
	}
	if t.layout != vkImageLayoutTransferDstOptimal {
		srcSt, srcAc := vkPipelineStage2TopOfPipeBit, vkAccess2None
		if t.layout == vkImageLayoutShaderReadOnlyOptimal {
			srcSt, srcAc = vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit
		}
		cmdImageBarrier2With(&s.scImgBar, &s.scDep, s.dev, s.activeCmd, t.img, vkImageAspectColorBit, t.layout, vkImageLayoutTransferDstOptimal, srcSt, srcAc, vkPipelineStage2AllTransferBit, vkAccess2TransferWriteBit)
		t.layout = vkImageLayoutTransferDstOptimal
	}
	var zeroColor [4]float32
	subRange := vkImageSubresourceRange{AspectMask: vkImageAspectColorBit, LevelCount: 1, LayerCount: 1}
	vkCall6(s.dev.dp.cmdClearColorImage, s.activeCmd, uintptr(t.img), vkImageLayoutTransferDstOptimal, uintptr(unsafe.Pointer(&zeroColor[0])), 1, uintptr(unsafe.Pointer(&subRange)))
	cmdImageBarrier2With(&s.scImgBar, &s.scDep, s.dev, s.activeCmd, t.img, vkImageAspectColorBit, vkImageLayoutTransferDstOptimal, vkImageLayoutTransferDstOptimal, vkPipelineStage2AllTransferBit, vkAccess2TransferWriteBit, vkPipelineStage2AllTransferBit, vkAccess2TransferWriteBit)
	if !t.dirtyTransfer {
		t.dirtyTransfer, s.dirtyTransfers = true, append(s.dirtyTransfers, t)
	}
}

func (s *vkUploadStore) EnsurePage(kind scene.AtlasKind, page atlas.PageID, width, height, bpp int, gen uint64) {
	if int(kind) >= len(s.atlasPages) || int(page) >= maxTrackedAtlasPages || width <= 0 || height <= 0 {
		return
	}
	vkFmt := [2]uint32{vkFormatR8Unorm, vkFormatR8G8B8A8Unorm}[bool2Int(bpp == 4)]
	slot := &s.atlasPages[kind][page]
	if slot.img != 0 && slot.w == width && slot.h == height && slot.fmt == vkFmt {
		if slot.gen != gen {
			slot.gen = gen
			s.clearTexZero(slot)
		}
		return
	}
	s.retireTex(*slot)
	*slot = vkTex{}
	if t, ok := s.dev.createTexture2D(uint32(width), uint32(height), vkFmt, vkImageUsageSampledBit|vkImageUsageTransferDstBit, vkComponentMapping{}); ok {
		t.bpp, t.gen = bpp, gen
		*slot = t
		s.clearTexZero(slot)
	}
}

func (s *vkUploadStore) UploadRect(kind scene.AtlasKind, page atlas.PageID, rect image.Rectangle, pix []byte, stride int) {
	if int(kind) < len(s.atlasPages) && int(page) < maxTrackedAtlasPages && !rect.Empty() && len(pix) > 0 {
		if slot, rw, rh := &s.atlasPages[kind][page], rect.Dx(), rect.Dy(); slot.img != 0 && rw*slot.bpp > 0 && stride >= rw*slot.bpp && len(pix) >= (rh-1)*stride+rw*slot.bpp {
			s.uploadRegion(slot, rect.Min.X, rect.Min.Y, rw, rh, stride, rw*slot.bpp, pix, true)
		}
	}
}

func (s *vkUploadStore) ReleasePage(kind scene.AtlasKind, page atlas.PageID) {
	if int(kind) < len(s.atlasPages) && int(page) < maxTrackedAtlasPages {
		s.retireTex(s.atlasPages[kind][page])
		s.atlasPages[kind][page] = vkTex{}
	}
}

func (s *vkUploadStore) sweepEvicted(cache *gpu.ImageCache, reg *gpu.TextureRegistry) {
	if cache != nil && len(s.images) > 0 && cache.EvictEpoch() != s.lastImgEvict {
		s.lastImgEvict = cache.EvictEpoch()
		for k, gt := range s.images {
			if !cache.Has(k, gt.gen) {
				s.retireTex(gt)
				delete(s.images, k)
			}
		}
	}
	if reg != nil && len(s.extImages) > 0 && reg.EvictEpoch() != s.lastExtEvict {
		s.lastExtEvict = reg.EvictEpoch()
		for k, ext := range s.extImages {
			if !reg.Has(k) {
				s.retireTex(ext.tex, ext.texUV, ext.texV)
				delete(s.extImages, k)
			}
		}
	}
}

func (s *vkUploadStore) ensureImage(cache *gpu.ImageCache, imageID uint16, curFrame uint64) vkTex {
	if cache == nil || imageID == 0 {
		return vkTex{}
	}
	f := cache.Frame()
	if f == 0 {
		f = curFrame
	}
	entry, ok := cache.Get(imageID, f)
	rb := entry.Width * entry.Format.BytesPerPixel()
	if !ok || entry.Width <= 0 || entry.Height <= 0 || rb == 0 || entry.Stride < rb || len(entry.Pix) < (entry.Height-1)*entry.Stride+rb {
		return vkTex{}
	}
	vkFmt := [3]uint32{vkFormatR8G8B8A8Unorm, vkFormatB8G8R8A8Unorm, vkFormatR8Unorm}[min(int(entry.Format), 2)]
	if gt, ok := s.images[imageID]; ok && gt.img != 0 && gt.w == entry.Width && gt.h == entry.Height && gt.fmt == vkFmt && gt.gen == entry.Generation {
		if gt.ver != entry.Version {
			if s.uploadRegion(&gt, 0, 0, entry.Width, entry.Height, entry.Stride, rb, entry.Pix, false) {
				gt.ver = entry.Version
			}
		}
		gt.lastUsed = curFrame
		s.images[imageID] = gt
		return gt
	}
	if t, ok := s.uploadNewTex2D(vkFmt, entry.Width, entry.Height, entry.Pix, entry.Stride, rb); ok {
		t.gen, t.ver, t.lastUsed = entry.Generation, entry.Version, curFrame
		s.retireTex(s.images[imageID])
		s.images[imageID] = t
		return t
	}
	return vkTex{}
}

func (s *vkUploadStore) lookupExternal(texID uint16) (gpuExtTex, bool) {
	if s == nil || texID == 0 {
		return gpuExtTex{}, false
	}
	ext, ok := s.extImages[texID]
	return ext, ok && ext.tex.view != 0
}

func (s *vkUploadStore) ensureExternal(reg *gpu.TextureRegistry, texID uint16, curFrame uint64) (gpuExtTex, bool) {
	if reg == nil || texID == 0 {
		return gpuExtTex{}, false
	}
	entry, ok := reg.GetOnTimeline(s.texTimeline, texID)
	if !ok || !entry.HasCur {
		return gpuExtTex{}, false
	}
	if ext, exists := s.extImages[texID]; exists && ext.tex.view != 0 {
		if ext.gen == entry.Gen {
			ext.lastUsed = curFrame
			s.acquireDMABufIfNeeded(texID, &ext)
			s.extImages[texID] = ext
			return ext, true
		}
		d := entry.Desc
		// Reuse the existing VkImageView when only the timeline semaphore value
		// advanced on the same intra-process exported VkImage (identified by Handle+AuxHandle).
		if d.Kind == gpu.ExternalHandleVkImage && ext.kind == gpu.ExternalHandleVkImage &&
			d.Handle != 0 && uintptr(ext.tex.img) == d.Handle &&
			d.AuxHandle != 0 && ext.srcAuxHandle == d.AuxHandle &&
			ext.w == d.Width && ext.h == d.Height && ext.fmt == d.Format {
			if d.BackendHint == gpu.BackendVulkan && d.SyncFence != 0 && d.SyncValue != 0 {
				ext.syncSem, ext.syncVal = vkSemaphore(d.SyncFence), d.SyncValue
			} else {
				ext.syncSem, ext.syncVal = 0, 0
			}
			ext.gen = entry.Gen
			ext.lastUsed = curFrame
			s.extImages[texID] = ext
			return ext, true
		}
	}
	d := entry.Desc
	nxt := gpuExtTex{kind: d.Kind, w: d.Width, h: d.Height, fmt: d.Format, cs: d.ColorSpace, rng: d.Range, gen: entry.Gen, lastUsed: curFrame, srcAuxHandle: d.AuxHandle}
	if d.BackendHint == gpu.BackendVulkan && d.SyncFence != 0 && d.SyncValue != 0 {
		nxt.syncSem, nxt.syncVal = vkSemaphore(d.SyncFence), d.SyncValue
	}
	vkFmt := [2]uint32{vkFormatR8G8B8A8Unorm, vkFormatB8G8R8A8Unorm}[bool2Int(d.Format == gpu.TexFormatBGRA8Premul)]
	switch d.Kind {
	case gpu.ExternalHandleVkImage:
		if d.Handle != 0 && d.Width > 0 && d.Height > 0 {
			vw, _ := s.dev.newImageView(vkImage(d.Handle), vkFmt, vkImageAspectColorBit)
			nxt.tex = vkTex{img: vkImage(d.Handle), view: vw, w: d.Width, h: d.Height, fmt: vkFmt, layout: vkImageLayoutShaderReadOnlyOptimal, unowned: true}
		}
	case gpu.ExternalHandleDMABuf:
		if s.dev.SupportsDMABuf() {
			nxt.tex, nxt.texUV, nxt.texV = s.importDMABuf(d)
		}
	case gpu.ExternalHandleSoftwareBuffer:
		if pl, ok := gpu.CPUPlanes(&d); ok {
			switch d.Format {
			case gpu.TexFormatI420:
				nxt.tex, _ = s.uploadNewTex2D(vkFormatR8Unorm, d.Width, d.Height, d.CPUPixels, pl.YStride, d.Width)
				nxt.texUV, _ = s.uploadNewTex2D(vkFormatR8Unorm, pl.ChromaW, pl.ChromaH, d.CPUChroma, pl.ChromaStride, pl.ChromaW)
				nxt.texV, _ = s.uploadNewTex2D(vkFormatR8Unorm, pl.ChromaW, pl.ChromaH, d.CPUChromaV, pl.ChromaStride, pl.ChromaW)
			case gpu.TexFormatNV12:
				nxt.tex, _ = s.uploadNewTex2D(vkFormatR8Unorm, d.Width, d.Height, d.CPUPixels, pl.YStride, d.Width)
				nxt.texUV, _ = s.uploadNewTex2D(vkFormatR8G8Unorm, pl.ChromaW, pl.ChromaH, d.CPUChroma, pl.ChromaStride, pl.ChromaW*2)
			default:
				nxt.tex, _ = s.uploadNewTex2D(vkFmt, d.Width, d.Height, d.CPUPixels, pl.YStride, d.Width*4)
			}
		}
	}
	if nxt.tex.view == 0 || (nxt.fmt.IsYCbCr() && nxt.texUV.view == 0) || (nxt.fmt == gpu.TexFormatI420 && nxt.texV.view == 0) {
		s.destroyTexs(&nxt.tex, &nxt.texUV, &nxt.texV)
		return gpuExtTex{}, false
	}
	if old, exists := s.extImages[texID]; exists {
		s.retireTex(old.tex, old.texUV, old.texV)
	}
	s.acquireDMABufIfNeeded(texID, &nxt)
	s.extImages[texID] = nxt
	return nxt, true
}

func dmaBufAcquireQueueFamily(hasForeign bool) uint32 {
	if hasForeign {
		return vkQueueFamilyForeignEXT
	}
	return vkQueueFamilyExternal
}

func (s *vkUploadStore) collectDMABufAcquireBarriers(ext *gpuExtTex, srcQ, dstQ uint32) ([3]vkImageMemoryBarrier2, int) {
	var bars [3]vkImageMemoryBarrier2
	if ext == nil {
		return bars, 0
	}
	n := 0
	for _, t := range [3]*vkTex{&ext.tex, &ext.texUV, &ext.texV} {
		if !t.needsForeignAcquire || t.img == 0 {
			continue
		}
		// Acquire imported DMA-BUF from foreign/external queue family using GENERAL -> SHADER_READ_ONLY_OPTIMAL.
		// NEVER use oldLayout = UNDEFINED, which permits drivers (Intel CCS / AMD DCC / ARM AFBC) to wipe imported pixels.
		bars[n] = vkImageMemoryBarrier2{
			vkStructureTypeImageMemoryBarrier2, 0,
			0, vkAccess2None,
			vkPipelineStage2FragmentShaderBit, vkAccess2ShaderSampledReadBit,
			u64(vkImageLayoutGeneral, vkImageLayoutShaderReadOnlyOptimal),
			u64(srcQ, dstQ),
			t.img,
			u64(vkImageAspectColorBit, 0), u64(1, 0), 1,
		}
		n++
	}
	return bars, n
}

func (s *vkUploadStore) acquireDMABufIfNeeded(texID uint16, ext *gpuExtTex) {
	if s == nil || s.dev == nil || s.activeCmd == 0 || ext == nil {
		return
	}
	srcQ := dmaBufAcquireQueueFamily(s.dev.hasQueueFamilyForeign)
	bars, n := s.collectDMABufAcquireBarriers(ext, srcQ, s.dev.qFamily)
	if n == 0 {
		return
	}
	s.scDep = vkDependencyInfo{vkStructureTypeDependencyInfo, 0, 0, 0, 0, 0, uint64(n), uint64(uintptr(unsafe.Pointer(&bars[0])))}
	vkCall2(s.dev.dp.cmdPipelineBarrier2, s.activeCmd, uintptr(unsafe.Pointer(&s.scDep)))
	runtime.KeepAlive(&bars)
	for _, t := range [3]*vkTex{&ext.tex, &ext.texUV, &ext.texV} {
		if t.needsForeignAcquire && t.img != 0 {
			t.layout = vkImageLayoutShaderReadOnlyOptimal
			t.needsForeignAcquire = false
		}
	}
	s.pendingExtAcquires = append(s.pendingExtAcquires, texID)
}

func useDMABufExplicitModifier(hasDRMModifiers bool, d gpu.ExternalTextureDesc) bool {
	return hasDRMModifiers && (d.HasDRMModifier || d.DRMModifier != 0)
}

type dmaBufPlaneSpec struct {
	fd     int32
	w, h   int
	vkFmt  uint32
	offset uint32
	stride uint32
}

func dmaBufPlaneSpecs(d gpu.ExternalTextureDesc) ([3]dmaBufPlaneSpec, int, bool) {
	var specs [3]dmaBufPlaneSpec
	pl, err := gpu.DMABufPlanes(&d)
	if err != nil {
		return specs, 0, false
	}
	var fmts [3]uint32
	switch d.Format {
	case gpu.TexFormatRGBA8Premul:
		fmts[0] = vkFormatR8G8B8A8Unorm
	case gpu.TexFormatBGRA8Premul:
		fmts[0] = vkFormatB8G8R8A8Unorm
	case gpu.TexFormatNV12:
		fmts[0], fmts[1] = vkFormatR8Unorm, vkFormatR8G8Unorm
	case gpu.TexFormatI420:
		fmts[0], fmts[1], fmts[2] = vkFormatR8Unorm, vkFormatR8Unorm, vkFormatR8Unorm
	default:
		return specs, 0, false
	}
	for i := range pl.Count {
		p := pl.Planes[i]
		specs[i] = dmaBufPlaneSpec{
			fd:     p.FD,
			w:      p.Width,
			h:      p.Height,
			vkFmt:  fmts[i],
			offset: p.Offset,
			stride: p.Stride,
		}
	}
	return specs, pl.Count, true
}

func resolveDMABufBindLayout(planeOffInLayout bool, offset uint64, req vkMemoryRequirements, prefersDedicated, requiresDedicated bool) (bindOff, allocSize uint64, useDedicated, ok bool) {
	if req.Size == 0 {
		return 0, 0, false, false
	}
	if offset == 0 {
		return 0, req.Size, prefersDedicated || requiresDedicated, true
	}
	if planeOffInLayout {
		// When the plane offset is encoded in VkSubresourceLayout.Offset, vkGetImageMemoryRequirements2
		// must cover [0, offset + planeSize). Reject drivers that ignore pPlaneLayouts[0].Offset on
		// single-plane formats (returning req.Size <= offset) rather than sampling out-of-bounds zeros.
		if req.Size <= offset {
			return 0, 0, false, false
		}
		return 0, req.Size, prefersDedicated || requiresDedicated, true
	}
	// Non-zero plane offset bound via vkBindImageMemory's memoryOffset.
	// Dedicated allocations forbid non-zero bind offsets (VUID-vkBindImageMemory-memory-01509),
	// and memoryOffset must satisfy req.Alignment (VUID-vkBindImageMemory-memoryOffset-01048).
	if requiresDedicated {
		return 0, 0, false, false
	}
	if req.Alignment > 0 && offset%req.Alignment != 0 {
		return 0, 0, false, false
	}
	if offset > ^uint64(0)-req.Size {
		return 0, 0, false, false
	}
	return offset, offset + req.Size, false, true
}

func (s *vkUploadStore) importDMABufWith(d gpu.ExternalTextureDesc, importPlane func(spec dmaBufPlaneSpec, explicitMod bool, drmModifier uint64) vkTex, destroyPlane func(*vkTex)) (vkTex, vkTex, vkTex) {
	specs, count, ok := dmaBufPlaneSpecs(d)
	if !ok {
		return vkTex{}, vkTex{}, vkTex{}
	}
	explicitMod := useDMABufExplicitModifier(s != nil && s.dev != nil && s.dev.hasDRMModifiers, d)
	var out [3]vkTex
	for i := range count {
		t := importPlane(specs[i], explicitMod, d.DRMModifier)
		if t.view == 0 {
			for j := range i {
				destroyPlane(&out[j])
			}
			if t.img != 0 || t.mem != 0 {
				destroyPlane(&t)
			}
			return vkTex{}, vkTex{}, vkTex{}
		}
		out[i] = t
	}
	return out[0], out[1], out[2]
}

func (s *vkUploadStore) importDMABuf(d gpu.ExternalTextureDesc) (vkTex, vkTex, vkTex) {
	return s.importDMABufWith(d, s.importDMABufPlane, s.dev.destroyTexture)
}

func (s *vkUploadStore) importDMABufPlane(spec dmaBufPlaneSpec, explicitMod bool, drmModifier uint64) vkTex {
	if s == nil || s.dev == nil || s.dev.dev == 0 || spec.fd < 0 || spec.w <= 0 || spec.h <= 0 {
		return vkTex{}
	}
	if maxDim := s.dev.pdProps.Limits.MaxImageDimension2D; maxDim > 0 && (uint32(spec.w) > maxDim || uint32(spec.h) > maxDim) {
		return vkTex{}
	}
	if explicitMod && spec.stride == 0 {
		return vkTex{}
	}
	dupFD, err := unix.FcntlInt(uintptr(spec.fd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil || dupFD < 0 {
		return vkTex{}
	}
	fdOwned := true
	defer func() {
		if fdOwned {
			_ = unix.Close(dupFD)
		}
	}()
	createPlaneImage := func(planeOff uint64) (vkImage, vkMemoryRequirements, bool, bool) {
		extCI := vkExternalMemoryImageCreateInfo{vkStructureTypeExternalMemoryImageCreateInfo, 0, vkExternalMemoryHandleTypeDmaBufBit}
		ici := vkImageCreateInfo{vkStructureTypeImageCreateInfo, uint64(uintptr(unsafe.Pointer(&extCI))), u64(0, vkImageType2D), u64(spec.vkFmt, uint32(spec.w)), u64(uint32(spec.h), 1), u64(1, 1), u64(vkSampleCount1Bit, vkImageTilingOptimal), u64(vkImageUsageSampledBit, 0)}
		var modInfo vkImageDrmFormatModifierExplicitCreateInfoEXT
		var plane vkSubresourceLayout
		if explicitMod {
			plane = vkSubresourceLayout{Offset: vkDeviceSize(planeOff), Size: 0, RowPitch: vkDeviceSize(spec.stride)}
			modInfo = vkImageDrmFormatModifierExplicitCreateInfoEXT{vkStructureTypeImageDrmFormatModifierExplicitCreateInfoEXT, uint64(uintptr(unsafe.Pointer(&extCI))), drmModifier, 1, uint64(uintptr(unsafe.Pointer(&plane)))}
			ici[1], ici[6] = uint64(uintptr(unsafe.Pointer(&modInfo))), u64(vkSampleCount1Bit, vkImageTilingDrmFormatModifierEXT)
		}
		var img vkImage
		res := vkCall4(s.dev.dp.createImage, s.dev.dev, uintptr(unsafe.Pointer(&ici)), 0, uintptr(unsafe.Pointer(&img)))
		runtime.KeepAlive(&extCI)
		runtime.KeepAlive(&plane)
		runtime.KeepAlive(&modInfo)
		runtime.KeepAlive(&ici)
		if res != vkSuccess || img == 0 {
			return 0, vkMemoryRequirements{}, false, false
		}
		var req vkMemoryRequirements
		prefersDedicated, requiresDedicated := false, false
		if s.dev.dp.getImageMemoryReqs2 != 0 {
			dedReq := vkMemoryDedicatedRequirements{SType: vkStructureTypeMemoryDedicatedRequirements}
			mr2 := vkMemoryRequirements2{SType: vkStructureTypeMemoryRequirements2, PNext: uintptr(unsafe.Pointer(&dedReq))}
			info2 := vkImageMemoryRequirementsInfo2{SType: vkStructureTypeImageMemoryRequirementsInfo2, Image: img}
			vkCall3(s.dev.dp.getImageMemoryReqs2, s.dev.dev, uintptr(unsafe.Pointer(&info2)), uintptr(unsafe.Pointer(&mr2)))
			runtime.KeepAlive(&dedReq)
			runtime.KeepAlive(&mr2)
			runtime.KeepAlive(&info2)
			req = mr2.MemoryRequirements
			prefersDedicated = dedReq.PrefersDedicatedAllocation != 0
			requiresDedicated = dedReq.RequiresDedicatedAllocation != 0
		} else {
			vkCall3(s.dev.dp.getImageMemoryReqs, s.dev.dev, uintptr(img), uintptr(unsafe.Pointer(&req)))
		}
		return img, req, prefersDedicated, requiresDedicated
	}
	// Prefer binding non-zero plane offsets via vkBindImageMemory (with pPlaneLayouts[0].Offset = 0),
	// which works across both NVIDIA (which ignores pPlaneLayouts[0].Offset on single-plane formats)
	// and Mesa when spec.offset satisfies req.Alignment and !requiresDedicated. Fall back to encoding
	// spec.offset in pPlaneLayouts[0].Offset when explicitMod is active and bind-offset is disallowed.
	img, req, prefersDedicated, requiresDedicated := createPlaneImage(0)
	if img == 0 {
		return vkTex{}
	}
	bindOff, allocSize, useDedicated, ok := resolveDMABufBindLayout(false, uint64(spec.offset), req, prefersDedicated, requiresDedicated)
	if !ok && explicitMod && spec.offset > 0 {
		s.dev.destroyHandles(s.dev.dp.destroyImage, img)
		img, req, prefersDedicated, requiresDedicated = createPlaneImage(uint64(spec.offset))
		if img == 0 {
			return vkTex{}
		}
		bindOff, allocSize, useDedicated, ok = resolveDMABufBindLayout(true, uint64(spec.offset), req, prefersDedicated, requiresDedicated)
	}
	if !ok {
		s.dev.destroyHandles(s.dev.dp.destroyImage, img)
		return vkTex{}
	}
	typeBits := req.MemoryTypeBits
	if s.dev.dp.getMemoryFdPropertiesKHR != 0 {
		fdProps := vkMemoryFdPropertiesKHR{SType: vkStructureTypeMemoryFdPropertiesKHR}
		fdRes := vkCall4(s.dev.dp.getMemoryFdPropertiesKHR, s.dev.dev, vkExternalMemoryHandleTypeDmaBufBit, uintptr(dupFD), uintptr(unsafe.Pointer(&fdProps)))
		runtime.KeepAlive(&fdProps)
		if fdRes != vkSuccess {
			s.dev.destroyHandles(s.dev.dp.destroyImage, img)
			return vkTex{}
		}
		typeBits &= fdProps.MemoryTypeBits
	}
	memIdx, _, ok := s.dev.findMemoryType(typeBits, 0, vkMemoryPropertyDeviceLocalBit)
	var dedInfo vkMemoryDedicatedAllocateInfo
	var impNext uint64
	if useDedicated {
		dedInfo = vkMemoryDedicatedAllocateInfo{SType: vkStructureTypeMemoryDedicatedAllocateInfo, Image: img}
		impNext = uint64(uintptr(unsafe.Pointer(&dedInfo)))
	}
	impFD := vkImportMemoryFdInfoKHR{vkStructureTypeImportMemoryFdInfoKHR, impNext, u64(vkExternalMemoryHandleTypeDmaBufBit, uint32(dupFD))}
	var mem vkDeviceMemory
	if ok {
		mem = s.dev.allocMem(allocSize, memIdx, uintptr(unsafe.Pointer(&impFD)))
	}
	runtime.KeepAlive(&dedInfo)
	runtime.KeepAlive(&impFD)
	if mem != 0 {
		// Per VK_KHR_external_memory_fd, successful vkAllocateMemory takes ownership of dupFD.
		fdOwned = false
	}
	var vw vkImageView
	if mem == 0 || vkCall4(s.dev.dp.bindImageMemory, s.dev.dev, uintptr(img), uintptr(mem), uintptr(bindOff)) != vkSuccess || !func() bool { vw, ok = s.dev.newImageView(img, spec.vkFmt, vkImageAspectColorBit); return ok }() {
		s.dev.destroyHandles(s.dev.dp.destroyImage, img)
		s.dev.destroyHandles(s.dev.dp.freeMemory, mem)
		return vkTex{}
	}
	return vkTex{img: img, view: vw, mem: mem, w: spec.w, h: spec.h, fmt: spec.vkFmt, layout: vkImageLayoutGeneral, byteSize: allocSize, needsForeignAcquire: true}
}

func (s *vkUploadStore) destroyTexs(ts ...*vkTex) {
	for _, t := range ts {
		s.dev.destroyTexture(t)
	}
}

func (s *vkUploadStore) destroy() {
	if s == nil {
		return
	}
	for i := range s.stageBuf {
		s.stageBuf[i].destroy(s.dev)
	}
	s.drainRetired(0, true)
	for k := range s.atlasPages {
		for p := range s.atlasPages[k] {
			s.dev.destroyTexture(&s.atlasPages[k][p])
		}
	}
	for _, img := range s.images {
		s.dev.destroyTexture(&img)
	}
	for _, ext := range s.extImages {
		s.destroyTexs(&ext.tex, &ext.texUV, &ext.texV)
	}
	clear(s.images)
	clear(s.extImages)
	s.destroyTexs(&s.whiteTex, &s.zeroTex)
}
