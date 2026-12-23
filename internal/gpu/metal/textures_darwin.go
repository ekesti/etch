//go:build darwin

package metal

import (
	"image"
	"os"
	"runtime"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

type (
	gpuAtlasPage struct {
		tex                            id
		rid                            uint64
		w, h, bpp                      int
		pixelFmt, gen, byteSz          uint64
		volatile, uploaded, needsClear bool
	}
	gpuExtTex struct {
		kind             gpu.ExternalHandleKind
		tex, texUV, texV id
		rid, ridUV, ridV uint64
		w, h             int
		fmt              gpu.TextureFormat
		cs               gpu.YCbCrColorSpace
		rng              gpu.YCbCrRange
		gen              uint32
		lastUsed, iosurf uint64
		syncEvent        id
		syncValue        uint64
	}
	gpuImageTex struct {
		tex                                         id
		rid                                         uint64
		w, h                                        int
		fmt                                         gpu.ImageFormat
		pixelFmt, gen, ver, lastUsed, byteSize      uint64
		volatile                                    bool
	}
	exportRT struct {
		tex       id
		iosurf    uintptr
		w, h      int
		signalVal uint64
	}
	transientTex struct {
		tex            id
		rid            uint64
		w, h           int
		validW, validH int
		fmt            uint64
		usage          uint64
		frameSeq       uint64
	}
	stagedUploadStore struct {
		mtlDev, queue, activeCmd, activeBlit, whiteTex, zeroTex id
		whiteRID, zeroRID                                       uint64
		resSet                                                  *residencySet
		useSharedTextures, needResync, hasVolatileAtlas         bool
		stageBuf                                                [maxInFlight]umaBuffer
		zeroStageBuf                                            umaBuffer
		retiredObjs                                             [maxInFlight][]id
		retiredIOSurfs                                          [maxInFlight][]uintptr
		retiredCFRefs                                           [maxInFlight][]uintptr
		stageOffset, lastEvictEpoch, lastExtEvictEpoch, texTimeline uint64
		stageSlot                                               int
		atlasPages                                              [3][maxTrackedAtlasPages]gpuAtlasPage
		images                                                  map[uint16]gpuImageTex
		extImages                                               map[uint16]gpuExtTex
		frameUploaded                                           uint64
		frameCopies                                             uint32
		fallbackPx                                              [4]byte
	}
)

func newStagedUploadStoreWithMode(mtlDev id, useShared bool) *stagedUploadStore {
	s := &stagedUploadStore{mtlDev: mtlDev, useSharedTextures: useShared, images: make(map[uint16]gpuImageTex, 32), extImages: make(map[uint16]gpuExtTex, 16)}
	for i := range s.stageBuf {
		s.stageBuf[i].writeCombined = true
	}
	return s
}
func (s *stagedUploadStore) retireObj(obj id) {
	if obj != 0 {
		s.retiredObjs[s.stageSlot] = append(s.retiredObjs[s.stageSlot], obj)
	}
}
func (s *stagedUploadStore) retireIOSurface(surf uintptr) {
	if surf != 0 {
		s.retiredIOSurfs[s.stageSlot] = append(s.retiredIOSurfs[s.stageSlot], surf)
	}
}
func (s *stagedUploadStore) retireCFRef(ref uintptr) {
	if ref != 0 {
		s.retiredCFRefs[s.stageSlot] = append(s.retiredCFRefs[s.stageSlot], ref)
	}
}
var zeroTexStrip [65536]byte

func (s *stagedUploadStore) retireExt(ext gpuExtTex) {
	s.retireObj(ext.tex)
	s.retireObj(ext.texUV)
	s.retireObj(ext.texV)
	s.retireObj(ext.syncEvent)
	s.retireIOSurface(uintptr(ext.iosurf))
}
func (s *stagedUploadStore) drainSlot(slotIdx int) {
	for _, obj := range s.retiredObjs[slotIdx] {
		s.resSet.releaseTex(obj)
	}
	for _, surf := range s.retiredIOSurfs[slotIdx] {
		ioSurfaceReleaseUse(surf)
	}
	for _, ref := range s.retiredCFRefs[slotIdx] {
		cfRelease(ref)
	}
	s.retiredObjs[slotIdx], s.retiredIOSurfs[slotIdx], s.retiredCFRefs[slotIdx] = s.retiredObjs[slotIdx][:0], s.retiredIOSurfs[slotIdx][:0], s.retiredCFRefs[slotIdx][:0]
}
func (s *stagedUploadStore) destroy() {
	s.endBlitIfOpen()
	s.activeCmd = 0
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	for _, ext := range s.extImages {
		s.retireExt(ext)
	}
	for i := range s.stageBuf {
		s.stageBuf[i].destroy(s.resSet)
		s.drainSlot(i)
	}
	s.zeroStageBuf.destroy(s.resSet)
	for k := range s.atlasPages {
		for p := range s.atlasPages[k] {
			s.resSet.releaseTex(s.atlasPages[k][p].tex)
		}
		s.atlasPages[k] = [maxTrackedAtlasPages]gpuAtlasPage{}
	}
	for _, img := range s.images {
		s.resSet.releaseTex(img.tex)
	}
	clear(s.images)
	clear(s.extImages)
	s.resSet.releaseTex(s.whiteTex)
	s.resSet.releaseTex(s.zeroTex)
	s.whiteTex, s.zeroTex, s.whiteRID, s.zeroRID = 0, 0, 0, 0
}
func texRID(tex id) uint64 {
	if tex == 0 {
		return 0
	}
	return uint64(msg0(tex, selGpuResourceID))
}
func (s *stagedUploadStore) beginFrame(cmd id, slotIdx int) {
	s.drainSlot(slotIdx)
	s.activeCmd, s.activeBlit, s.stageSlot, s.stageOffset, s.frameUploaded, s.frameCopies, s.needResync = cmd, 0, slotIdx, 0, 0, 0, false
}
func (s *stagedUploadStore) ensureFallbackTex(dst *id, dstRID *uint64, pf uint64, val byte) (id, uint64) {
	if *dst == 0 {
		s.fallbackPx = [4]byte{val}
		*dst = s.uploadNewTex2D(pf, 1, 1, s.fallbackPx[:], 4, [2]int{1, 4}[bool2Int(pf == mtlPixelFormatRGBA8Unorm)], 0)
		*dstRID = texRID(*dst)
	}
	return *dst, *dstRID
}
func (s *stagedUploadStore) ensureWhiteTex() id {
	tex, _ := s.ensureFallbackTex(&s.whiteTex, &s.whiteRID, mtlPixelFormatR8Unorm, 0xFF)
	return tex
}
func (s *stagedUploadStore) ensureWhiteTexRID() (id, uint64) {
	return s.ensureFallbackTex(&s.whiteTex, &s.whiteRID, mtlPixelFormatR8Unorm, 0xFF)
}
func (s *stagedUploadStore) ensureZeroTex() id {
	tex, _ := s.ensureFallbackTex(&s.zeroTex, &s.zeroRID, mtlPixelFormatRGBA8Unorm, 0)
	return tex
}
func (s *stagedUploadStore) ensureZeroTexRID() (id, uint64) {
	return s.ensureFallbackTex(&s.zeroTex, &s.zeroRID, mtlPixelFormatRGBA8Unorm, 0)
}
func (s *stagedUploadStore) endBlitIfOpen() {
	s.endBlitWithFence(0)
}
func (s *stagedUploadStore) endBlitWithFence(fence id) bool {
	if s.activeBlit != 0 {
		if fence != 0 {
			msg1(s.activeBlit, selUpdateFence, uintptr(fence))
		}
		msg0(s.activeBlit, selEndEncoding)
		releaseObj(s.activeBlit)
		s.activeBlit = 0
		return true
	}
	return false
}
func (s *stagedUploadStore) ensureBlit() id {
	if s.activeBlit == 0 && s.activeCmd == 0 && s.queue != 0 {
		if s.activeCmd = msg0(s.queue, selCommandBufferWithUnretainedRefs); s.activeCmd != 0 {
			msg0(s.activeCmd, selRetain)
		}
	}
	if s.activeBlit == 0 && s.activeCmd != 0 {
		if s.activeBlit = msg0(s.activeCmd, selBlitCommandEncoder); s.activeBlit != 0 {
			msg0(s.activeBlit, selRetain)
		}
	}
	return s.activeBlit
}
func (s *stagedUploadStore) allocStage(size uint64) (id, unsafe.Pointer, uint64) {
	sb, aligned := &s.stageBuf[s.stageSlot], (s.stageOffset+15)&^15
	if sb.buf == 0 || sb.volatile || sb.capBytes < aligned+size {
		if sb.buf != 0 && aligned > 0 {
			s.retireObj(sb.buf)
			*sb, aligned = umaBuffer{writeCombined: true}, 0
		}
		sb.ensure(s.mtlDev, s.resSet, max(aligned+size, defaultStagingBytes))
	}
	if sb.ptr == nil {
		return 0, nil, 0
	}
	s.stageOffset = aligned + size
	return sb.buf, unsafe.Add(sb.ptr, aligned), aligned
}
func (s *stagedUploadStore) sweepEvicted(cache *gpu.ImageCache, reg *gpu.TextureRegistry) {
	if cache != nil && len(s.images) > 0 && cache.EvictEpoch() != s.lastEvictEpoch {
		s.lastEvictEpoch = cache.EvictEpoch()
		for k, gt := range s.images {
			if !cache.Has(k, gt.gen) {
				s.retireObj(gt.tex)
				delete(s.images, k)
			}
		}
	}
	if reg != nil && len(s.extImages) > 0 && reg.EvictEpoch() != s.lastExtEvictEpoch {
		s.lastExtEvictEpoch = reg.EvictEpoch()
		for k, ext := range s.extImages {
			if !reg.Has(k) {
				s.retireExt(ext)
				delete(s.extImages, k)
			}
		}
	}
}
func (s *stagedUploadStore) clearAtlasTexture(tex id, w, h, bpp int) bool {
	rowBytes := w * bpp
	if tex == 0 || w <= 0 || h <= 0 || rowBytes <= 0 {
		return true
	}
	if s.useSharedTextures {
		strip := zeroTexStrip[:]
		if rowBytes > len(strip) {
			strip = make([]byte, rowBytes)
		}
		for y, step := 0, max(len(strip)/rowBytes, 1); y < h; y += step {
			ch := min(step, h-y)
			texReplaceRegion(tex, mtlRegion{mtlOrigin{0, uint64(y), 0}, mtlSize{uint64(w), uint64(ch), 1}}, 0, unsafe.Pointer(&strip[0]), uint64(rowBytes))
		}
		runtime.KeepAlive(strip)
		return true
	}
	blit := s.ensureBlit()
	if blit == 0 {
		return false
	}
	if s.zeroStageBuf.ensureExact(s.mtlDev, s.resSet, max(65536, uint64(rowBytes))) && s.zeroStageBuf.ptr != nil {
		clear(unsafe.Slice((*byte)(s.zeroStageBuf.ptr), s.zeroStageBuf.capBytes))
	}
	if s.zeroStageBuf.buf == 0 || s.zeroStageBuf.ptr == nil {
		return false
	}
	for y, step := 0, max(int(s.zeroStageBuf.capBytes)/rowBytes, 1); y < h; y += step {
		ch := min(step, h-y)
		blitCopyBufferToTexture(blit, s.zeroStageBuf.buf, 0, uint64(rowBytes), uint64(rowBytes*ch), mtlSize{uint64(w), uint64(ch), 1}, tex, 0, 0, mtlOrigin{0, uint64(y), 0})
	}
	return true
}
func (s *stagedUploadStore) EnsurePage(kind scene.AtlasKind, page atlas.PageID, width, height, bpp int, gen uint64) {
	if int(kind) >= len(s.atlasPages) || int(page) >= maxTrackedAtlasPages || width <= 0 || height <= 0 {
		return
	}
	pf, sm := [2]uint64{mtlPixelFormatR8Unorm, mtlPixelFormatRGBA8Unorm}[bool2Int(bpp == 4)], [2]uint64{mtlStorageModePrivate, mtlStorageModeShared}[bool2Int(s.useSharedTextures)]
	slot := &s.atlasPages[kind][page]
	if slot.tex != 0 && slot.w == width && slot.h == height && slot.pixelFmt == pf && (!s.useSharedTextures || slot.gen == gen) {
		wasVol := slot.volatile
		if !setVolatile(slot.tex, &slot.volatile, false) {
			if wasVol {
				s.resSet.add(slot.tex)
			}
			if slot.gen != gen || slot.needsClear {
				if slot.gen != gen {
					slot.gen, slot.uploaded = gen, false
				}
				slot.needsClear = !s.clearAtlasTexture(slot.tex, width, height, bpp)
			}
			return
		}
		s.needResync = true
	}
	s.retireObj(slot.tex)
	tex := createTexture2DWithSwizzle(s.mtlDev, pf, width, height, sm, mtlTextureUsageShaderRead, 0)
	s.resSet.add(tex)
	*slot = gpuAtlasPage{tex, texRID(tex), width, height, bpp, pf, gen, uint64(width * height * bpp), false, false, tex != 0 && !s.clearAtlasTexture(tex, width, height, bpp)}
}
func (s *stagedUploadStore) uploadRegion(tex id, org mtlOrigin, rw, rh, stride, rowBytes int, pix []byte) bool {
	return s.uploadRegionMode(tex, org, rw, rh, stride, rowBytes, pix, false)
}
func (s *stagedUploadStore) uploadRegionMode(tex id, org mtlOrigin, rw, rh, stride, rowBytes int, pix []byte, forceBlit bool) bool {
	tot := uint64(rowBytes * rh)
	if s.useSharedTextures && !forceBlit {
		texReplaceRegion(tex, mtlRegion{org, mtlSize{uint64(rw), uint64(rh), 1}}, 0, unsafe.Pointer(&pix[0]), uint64(stride))
		runtime.KeepAlive(pix)
	} else if blit := s.ensureBlit(); blit != 0 {
		buf, ptr, off := s.allocStage(tot)
		if ptr == nil {
			return false
		}
		for y, d := 0, unsafe.Slice((*byte)(ptr), tot); y < rh; y++ {
			copy(d[y*rowBytes:(y+1)*rowBytes], pix[y*stride:y*stride+rowBytes])
		}
		blitCopyBufferToTexture(blit, buf, off, uint64(rowBytes), tot, mtlSize{uint64(rw), uint64(rh), 1}, tex, 0, 0, org)
	} else {
		return false
	}
	s.frameUploaded, s.frameCopies = s.frameUploaded+tot, s.frameCopies+1
	return true
}
func (s *stagedUploadStore) UploadRect(kind scene.AtlasKind, page atlas.PageID, rect image.Rectangle, pix []byte, stride int) {
	if int(kind) >= len(s.atlasPages) || int(page) >= maxTrackedAtlasPages || rect.Empty() || len(pix) == 0 {
		return
	}
	slot, rw, rh := &s.atlasPages[kind][page], rect.Dx(), rect.Dy()
	if rb := rw * slot.bpp; slot.tex != 0 && rb > 0 && stride >= rb && len(pix) >= (rh-1)*stride+rb {
		if slot.volatile {
			if setVolatile(slot.tex, &slot.volatile, false) {
				s.needResync = true
			} else {
				s.resSet.add(slot.tex)
			}
		}
		if slot.needsClear && s.clearAtlasTexture(slot.tex, slot.w, slot.h, slot.bpp) {
			slot.needsClear = false
		}
		// Avoid pipeline-stalling waitAllInFlight(): when overwriting an already-used page on UMA, stage via GPU blit on the FIFO command buffer.
		forceBlit := s.useSharedTextures && slot.uploaded && s.activeCmd != 0
		if s.uploadRegionMode(slot.tex, mtlOrigin{uint64(rect.Min.X), uint64(rect.Min.Y), 0}, rw, rh, stride, rb, pix, forceBlit) {
			slot.uploaded = true
		}
	}
}
func (s *stagedUploadStore) ReleasePage(kind scene.AtlasKind, page atlas.PageID) {
	if int(kind) < len(s.atlasPages) && int(page) < maxTrackedAtlasPages {
		s.retireObj(s.atlasPages[kind][page].tex)
		s.atlasPages[kind][page] = gpuAtlasPage{}
	}
}
func (s *stagedUploadStore) atlasTexture(kind scene.AtlasKind, page uint16) id {
	if int(kind) < len(s.atlasPages) && int(page) < maxTrackedAtlasPages {
		return s.atlasPages[kind][page].tex
	}
	return 0
}
func (s *stagedUploadStore) atlasTextureWithRID(kind scene.AtlasKind, page uint16) (id, uint64) {
	if int(kind) < len(s.atlasPages) && int(page) < maxTrackedAtlasPages {
		ap := &s.atlasPages[kind][page]
		return ap.tex, ap.rid
	}
	return 0, 0
}
func (s *stagedUploadStore) ensureImage(cache *gpu.ImageCache, imageID uint16, curFrame uint64) id {
	tex, _ := s.ensureImageRID(cache, imageID, curFrame)
	return tex
}
func (s *stagedUploadStore) ensureImageRID(cache *gpu.ImageCache, imageID uint16, curFrame uint64) (id, uint64) {
	if cache == nil || imageID == 0 {
		return 0, 0
	}
	f := cache.Frame()
	if f == 0 {
		f = curFrame
	}
	entry, ok := cache.Get(imageID, f)
	rb := entry.Width * entry.Format.BytesPerPixel()
	if !ok || entry.Width <= 0 || entry.Height <= 0 || rb == 0 || entry.Stride < rb || len(entry.Pix) < (entry.Height-1)*entry.Stride+rb {
		return 0, 0
	}
	pf, swz := [3]uint64{mtlPixelFormatRGBA8Unorm, mtlPixelFormatBGRA8Unorm, mtlPixelFormatR8Unorm}[min(int(entry.Format), 2)], uint32(0)
	if entry.Format == gpu.FormatA8 {
		swz = mtlTextureSwizzleRRRR
	}
	gt, exists := s.images[imageID]
	reup := !exists || gt.w != entry.Width || gt.h != entry.Height || gt.pixelFmt != pf || gt.fmt != entry.Format || gt.gen != entry.Generation
	if exists && gt.volatile {
		if setVolatile(gt.tex, &gt.volatile, false) {
			s.retireObj(gt.tex)
			gt.tex, gt.rid, reup = 0, 0, true
		} else {
			s.resSet.add(gt.tex)
		}
	}
	if !reup {
		if gt.ver != entry.Version {
			// Reuse gt.tex in place without MTLTexture reallocation.
			// On UMA with an active command buffer, stage through the FIFO blit
			// encoder so in-flight GPU frames never race with CPU texReplaceRegion.
			forceBlit := s.useSharedTextures && s.activeCmd != 0
			if s.uploadRegionMode(gt.tex, mtlOrigin{}, entry.Width, entry.Height, entry.Stride, rb, entry.Pix, forceBlit) {
				gt.ver = entry.Version
			}
		}
		gt.lastUsed = curFrame
		s.images[imageID] = gt
		return gt.tex, gt.rid
	}
	if tex := s.uploadNewTex2D(pf, entry.Width, entry.Height, entry.Pix, entry.Stride, rb, swz); tex != 0 {
		s.retireObj(gt.tex)
		rid := texRID(tex)
		s.images[imageID] = gpuImageTex{tex, rid, entry.Width, entry.Height, entry.Format, pf, entry.Generation, entry.Version, curFrame, uint64(rb * entry.Height), false}
		return tex, rid
	}
	return 0, 0
}
func (s *stagedUploadStore) uploadNewTex2D(pf uint64, w, h int, pix []byte, stride, rowBytes int, swz uint32) id {
	sm := [2]uint64{mtlStorageModePrivate, mtlStorageModeShared}[bool2Int(s.useSharedTextures)]
	tex := createTexture2DWithSwizzle(s.mtlDev, pf, w, h, sm, mtlTextureUsageShaderRead, swz)
	if tex == 0 || !s.uploadRegion(tex, mtlOrigin{}, w, h, stride, rowBytes, pix) {
		releaseObj(tex)
		return 0
	}
	s.resSet.add(tex)
	return tex
}
func (s *stagedUploadStore) lookupExternal(texID uint16) (gpuExtTex, bool) {
	if texID == 0 {
		return gpuExtTex{}, false
	}
	ext, ok := s.extImages[texID]
	return ext, ok && ext.tex != 0
}
func (s *stagedUploadStore) ensureExternal(reg *gpu.TextureRegistry, texID uint16, curFrame uint64) (gpuExtTex, bool) {
	if reg == nil || texID == 0 {
		return gpuExtTex{}, false
	}
	entry, ok := reg.GetOnTimeline(s.texTimeline, texID)
	if !ok || !entry.HasCur {
		return gpuExtTex{}, false
	}
	if ext, exists := s.extImages[texID]; exists && ext.gen == entry.Gen && ext.tex != 0 {
		ext.lastUsed = curFrame
		s.extImages[texID] = ext
		return ext, true
	}
	d := entry.Desc
	nxt := gpuExtTex{kind: d.Kind, w: d.Width, h: d.Height, fmt: d.Format, cs: d.ColorSpace, rng: d.Range, gen: entry.Gen, lastUsed: curFrame}
	switch d.Kind {
	case gpu.ExternalHandleMTLTexture:
		if nxt.tex = id(d.Handle); nxt.tex != 0 {
			msg0(nxt.tex, selRetain)
		}
	case gpu.ExternalHandleIOSurface:
		surf := d.Handle
		sw, sh, ioFmt, planes := ioSurfaceDims(surf)
		if nxt.w, nxt.h = max(sw, d.Width), max(sh, d.Height); surf == 0 || nxt.w <= 0 || nxt.h <= 0 {
			return gpuExtTex{}, false
		}
		ioSurfaceRetainUse(surf)
		nxt.iosurf = uint64(surf)
		if d.Format == gpu.TexFormatI420 || planes >= 3 || ioFmt == 0x79343230 || ioFmt == 0x66343230 {
			uW, uH := ioSurfacePlaneDims(surf, 1)
			if uW <= 0 || uH <= 0 {
				uW, uH = gpu.ChromaSize420(nxt.w, nxt.h)
			}
			vW, vH := ioSurfacePlaneDims(surf, 2)
			if vW <= 0 || vH <= 0 {
				vW, vH = uW, uH
			}
			nxt.tex, nxt.texUV, nxt.texV, nxt.fmt = createIOSurfaceTexture2D(s.mtlDev, mtlPixelFormatR8Unorm, nxt.w, nxt.h, surf, 0), createIOSurfaceTexture2D(s.mtlDev, mtlPixelFormatR8Unorm, uW, uH, surf, 1), createIOSurfaceTexture2D(s.mtlDev, mtlPixelFormatR8Unorm, vW, vH, surf, 2), gpu.TexFormatI420
			if ioFmt == 0x66343230 {
				nxt.rng = gpu.YCbCrRangeFull
			}
			break
		}
		if d.Format == gpu.TexFormatNV12 || planes == 2 || ioFmt == 0x34323076 || ioFmt == 0x34323066 {
			uvW, uvH := ioSurfacePlaneDims(surf, 1)
			if uvW <= 0 || uvH <= 0 {
				uvW, uvH = gpu.ChromaSize420(nxt.w, nxt.h)
			}
			nxt.tex, nxt.texUV, nxt.fmt = createIOSurfaceTexture2D(s.mtlDev, mtlPixelFormatR8Unorm, nxt.w, nxt.h, surf, 0), createIOSurfaceTexture2D(s.mtlDev, mtlPixelFormatRG8Unorm, uvW, uvH, surf, 1), gpu.TexFormatNV12
			if ioFmt == 0x34323066 {
				nxt.rng = gpu.YCbCrRangeFull
			}
			break
		}
		pf := mtlPixelFormatBGRA8Unorm
		nxt.fmt = gpu.TexFormatBGRA8Premul
		if ioFmt == 0x52474241 || (d.Format == gpu.TexFormatRGBA8Premul && ioFmt != 0x42475241) {
			pf, nxt.fmt = mtlPixelFormatRGBA8Unorm, gpu.TexFormatRGBA8Premul
		}
		nxt.tex = createIOSurfaceTexture2D(s.mtlDev, pf, nxt.w, nxt.h, surf, 0)
	case gpu.ExternalHandleSoftwareBuffer:
		if l, ok := gpu.CPUPlanes(&d); ok {
			switch d.Format {
			case gpu.TexFormatI420:
				nxt.tex = s.uploadNewTex2D(mtlPixelFormatR8Unorm, d.Width, d.Height, d.CPUPixels, l.YStride, d.Width, 0)
				nxt.texUV = s.uploadNewTex2D(mtlPixelFormatR8Unorm, l.ChromaW, l.ChromaH, d.CPUChroma, l.ChromaStride, l.ChromaW, 0)
				nxt.texV = s.uploadNewTex2D(mtlPixelFormatR8Unorm, l.ChromaW, l.ChromaH, d.CPUChromaV, l.ChromaStride, l.ChromaW, 0)
			case gpu.TexFormatNV12:
				nxt.tex = s.uploadNewTex2D(mtlPixelFormatR8Unorm, d.Width, d.Height, d.CPUPixels, l.YStride, d.Width, 0)
				nxt.texUV = s.uploadNewTex2D(mtlPixelFormatRG8Unorm, l.ChromaW, l.ChromaH, d.CPUChroma, l.ChromaStride, l.ChromaW*2, 0)
			default:
				pf := [2]uint64{mtlPixelFormatRGBA8Unorm, mtlPixelFormatBGRA8Unorm}[bool2Int(d.Format == gpu.TexFormatBGRA8Premul)]
				nxt.tex = s.uploadNewTex2D(pf, d.Width, d.Height, d.CPUPixels, l.YStride, d.Width*4, 0)
			}
		}
	}
	if nxt.tex == 0 || (nxt.fmt == gpu.TexFormatNV12 && nxt.texUV == 0) || (nxt.fmt == gpu.TexFormatI420 && (nxt.texUV == 0 || nxt.texV == 0)) {
		s.resSet.releaseTex(nxt.tex)
		s.resSet.releaseTex(nxt.texUV)
		s.resSet.releaseTex(nxt.texV)
		ioSurfaceReleaseUse(uintptr(nxt.iosurf))
		return gpuExtTex{}, false
	}
	if d.SyncFence != 0 && d.BackendHint == gpu.BackendMetal && d.Kind != gpu.ExternalHandleSoftwareBuffer {
		nxt.syncEvent, nxt.syncValue = id(d.SyncFence), d.SyncValue
		msg0(nxt.syncEvent, selRetain)
	}
	nxt.rid, nxt.ridUV, nxt.ridV = texRID(nxt.tex), texRID(nxt.texUV), texRID(nxt.texV)
	for _, t := range [3]id{nxt.tex, nxt.texUV, nxt.texV} {
		s.resSet.add(t)
	}
	if old, exists := s.extImages[texID]; exists {
		s.retireExt(old)
	}
	s.extImages[texID] = nxt
	return nxt, true
}
func useSharedMode(mtlDev id) bool {
	return mtlDev != 0 && msg0(mtlDev, selHasUnifiedMemory)&0xff != 0 && os.Getenv("ETCH_METAL_STAGED_BLIT") != "1"
}
func mtlPixelFormatBPP(pf uint64) int {
	switch pf {
	case mtlPixelFormatR8Unorm:
		return 1
	case mtlPixelFormatRG8Unorm:
		return 2
	default:
		return 4
	}
}
func createIOSurfaceTexture2D(mtlDev id, pf uint64, w, h int, surf uintptr, plane uint64) id {
	if mtlDev == 0 || surf == 0 || w <= 0 || h <= 0 || w > maxIOSurfaceDim || h > maxIOSurfaceDim {
		return 0
	}
	bpr := ioSurfaceBytesPerRowOfPlane(surf, plane)
	minRow := w * mtlPixelFormatBPP(pf)
	align := rawLinearTextureAlignment(mtlDev, pf)
	if bpr < minRow || (align > 1 && bpr%align != 0) {
		return 0
	}
	desc := msg4(id(clsMTLTextureDescriptor), selTexture2DDescriptorWithPixelFormat, uintptr(pf), uintptr(w), uintptr(h), 0)
	if desc == 0 {
		return 0
	}
	msg1(desc, selSetStorageMode, uintptr(mtlStorageModeShared))
	msg1(desc, selSetUsage, uintptr(mtlTextureUsageShaderRead|mtlTextureUsageRenderTarget))
	return msg3(mtlDev, selNewTextureWithDescIOSurfacePlane, uintptr(desc), surf, uintptr(plane))
}
func createTexture2DWithSwizzle(mtlDev id, pf uint64, w, h int, sm, usage uint64, swz uint32) id {
	desc := msg4(id(clsMTLTextureDescriptor), selTexture2DDescriptorWithPixelFormat, uintptr(pf), uintptr(w), uintptr(h), 0)
	msg1(desc, selSetStorageMode, uintptr(sm))
	msg1(desc, selSetUsage, uintptr(usage))
	if swz != 0 {
		msg1(desc, selSetSwizzle, uintptr(swz))
	}
	return msg1(mtlDev, selNewTextureWithDescriptor, uintptr(desc))
}
