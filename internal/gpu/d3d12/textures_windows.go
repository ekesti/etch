//go:build windows && (amd64 || arm64)

package d3d12

import (
	"fmt"
	"image"
	"runtime"
	"sync/atomic"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/logging"
)

var log = logging.New("GPU").With("backend", "D3D12")

var nextTexUID atomic.Uint64

type gpuTex struct {
	res, sharedHandle uintptr
	uid               uint64
	srvIdx, uavIdx    uint32
	rtvIdx            uint32
	w, h              int
	validW, validH    int
	frameSeq          uint64
	lastUsedSeq       uint64
	fmt               uint32
	flags             uint32
	curState          uint32
	curLayout         uint32
	dirtyTransfer     bool
	inTexTable        bool
}

type gpuAtlasPage struct {
	tex    gpuTex
	bpp    int
	gen    uint64
	byteSz uint64
}

type gpuImageTex struct {
	tex                gpuTex
	fmt                gpu.ImageFormat
	gen, ver, lastUsed uint64
}

type gpuExtTex struct {
	kind                 gpu.ExternalHandleKind
	tex, texUV, texV     gpuTex
	w, h                 int
	fmt                  gpu.TextureFormat
	cs                   gpu.YCbCrColorSpace
	rng                  gpu.YCbCrRange
	gen                  uint32
	lastUsed             uint64
	srcHandle            uintptr
	srcAuxHandle         uintptr
	srcSyncFence         uintptr
	syncFence, syncVal   uint64
	ownedRes, ownedFence bool
}

type exportRT struct {
	tex       gpuTex
	signalVal uint64
}

type retiredRec struct {
	res, handle            uintptr
	srvIdx, uavIdx, rtvIdx uint32
	fenceVal               uint64
	inTexTable             bool
}

type stagedUploadStore struct {
	gpuDev            *Device
	dev, cl           uintptr
	srvPool, rtvPool  *descPool
	whiteTex, zeroTex gpuTex
	stageBuf          [maxInFlight]gpuBuf
	retired           []retiredRec
	dirtyTexs         []*gpuTex
	barScratch        []d3d12ResourceBarrier
	curFenceVal       uint64
	stageOffset       uint64
	stageSlot         int
	lastEvictEpoch    uint64
	lastExtEvictEpoch uint64
	texTimeline       uint64
	atlasPages        [3][maxTrackedAtlasPages]gpuAtlasPage
	images            map[uint16]gpuImageTex
	extImages         map[uint16]gpuExtTex
	frameUploaded     uint64
	frameCopies       uint32
	fallbackPx        [4]byte
	allocFailed       bool
}

func newStagedUploadStore(gpuDev *Device, dev uintptr, srvPool, rtvPool *descPool) *stagedUploadStore {
	return &stagedUploadStore{
		gpuDev:    gpuDev,
		dev:       dev,
		srvPool:   srvPool,
		rtvPool:   rtvPool,
		images:    make(map[uint16]gpuImageTex, 32),
		extImages: make(map[uint16]gpuExtTex, 16),
	}
}

func cleanDescIdx(idx uint32) uint32 {
	if idx == invalidDescIdx {
		return 0
	}
	return idx
}

func (s *stagedUploadStore) retireAt(fenceVal uint64, res, handle uintptr, srvIdx, uavIdx, rtvIdx uint32, inTexTable bool) {
	srvIdx, uavIdx, rtvIdx = cleanDescIdx(srvIdx), cleanDescIdx(uavIdx), cleanDescIdx(rtvIdx)
	if s != nil && (res != 0 || handle != 0 || srvIdx != 0 || uavIdx != 0 || rtvIdx != 0) {
		s.retired = append(s.retired, retiredRec{res: res, handle: handle, srvIdx: srvIdx, uavIdx: uavIdx, rtvIdx: rtvIdx, fenceVal: fenceVal, inTexTable: inTexTable})
	}
}

func (s *stagedUploadStore) retireTexAt(fenceVal uint64, ts ...gpuTex) {
	for _, t := range ts {
		s.retireAt(fenceVal, t.res, t.sharedHandle, t.srvIdx, t.uavIdx, t.rtvIdx, t.inTexTable)
	}
}

func (s *stagedUploadStore) retireTex(ts ...gpuTex) {
	s.retireTexAt(s.curFenceVal, ts...)
}

func (s *stagedUploadStore) drainRetired(completedVal uint64, all bool) {
	if s == nil {
		return
	}
	kept := s.retired[:0]
	for i := range s.retired {
		rec := s.retired[i]
		if all || rec.fenceVal <= completedVal {
			if rec.handle != 0 {
				procCloseHandle.Call(rec.handle)
			}
			releaseCOM(rec.res)
			s.srvPool.freeStaticEx(rec.srvIdx, rec.inTexTable)
			s.srvPool.freeStaticEx(rec.uavIdx, false)
			s.rtvPool.freeStaticEx(rec.rtvIdx, false)
		} else {
			kept = append(kept, rec)
		}
	}
	s.retired = kept
}

func (s *stagedUploadStore) beginFrame(cl uintptr, slotIdx int, completedVal, nextVal uint64) {
	s.drainRetired(completedVal, false)
	s.cl, s.stageSlot, s.curFenceVal, s.stageOffset, s.frameUploaded, s.frameCopies, s.allocFailed = cl, slotIdx, nextVal, 0, 0, 0, false
	s.dirtyTexs = s.dirtyTexs[:0]
}

// endUploads emits one batched ResourceBarrier transitioning all uploaded atlas
// textures from COPY_DEST to ALL_SHADER_RESOURCE.
func (s *stagedUploadStore) endUploads() {
	if s == nil || s.cl == 0 || len(s.dirtyTexs) == 0 {
		return
	}
	s.barScratch = s.barScratch[:0]
	for _, t := range s.dirtyTexs {
		if t != nil && t.res != 0 && t.dirtyTransfer {
			if t.curState != d3d12ResStateAllShaderRes {
				s.barScratch = append(s.barScratch, d3d12ResourceBarrier{
					Transition: d3d12ResourceTransitionBarrier{
						Resource: t.res, Subresource: 0xFFFFFFFF, StateBefore: t.curState, StateAfter: d3d12ResStateAllShaderRes,
					},
				})
				t.curState = d3d12ResStateAllShaderRes
				t.curLayout = d3d12BarrierLayoutShaderResource
			}
			t.dirtyTransfer = false
		}
	}
	if len(s.barScratch) > 0 {
		com3(s.cl, slotCLResourceBarrier, uintptr(len(s.barScratch)), uintptr(unsafe.Pointer(&s.barScratch[0])))
	}
	s.dirtyTexs = s.dirtyTexs[:0]
}

func (s *stagedUploadStore) allocStage(size uint64) (uintptr, unsafe.Pointer, uint64) {
	sb := &s.stageBuf[s.stageSlot]
	aligned := (s.stageOffset + 511) &^ 511 // D3D12_TEXTURE_DATA_PLACEMENT_ALIGNMENT = 512
	if sb.res == 0 || sb.capBytes < aligned+size {
		prevCap := sb.capBytes
		doubled := ^uint64(0)
		if prevCap <= ^uint64(0)/2 {
			doubled = prevCap * 2
		}
		if sb.res != 0 && aligned > 0 {
			s.retireAt(s.curFenceVal, sb.res, 0, 0, 0, 0, false)
			*sb = gpuBuf{}
			aligned = 0
		}
		if _, ok := sb.ensure(s.dev, max(doubled, aligned+size, defaultStagingBytes), 256); !ok {
			s.allocFailed = true
			return 0, nil, 0
		}
	}
	if sb.ptr == nil || sb.capBytes < aligned+size {
		s.allocFailed = true
		return 0, nil, 0
	}
	s.stageOffset = aligned + size
	return sb.res, unsafe.Add(sb.ptr, aligned), aligned
}

func createTex2D(dev uintptr, srvPool, rtvPool *descPool, pf uint32, w, h int, flags, initState, initLayout uint32, shared bool, compMap uint32) gpuTex {
	if dev == 0 || w <= 0 || h <= 0 {
		return gpuTex{}
	}
	heapFlags := uint32(d3d12HeapFlagNone)
	if shared {
		heapFlags = d3d12HeapFlagShared
	}
	hp := d3d12HeapProperties{Type: d3d12HeapTypeDefault}
	desc := d3d12ResourceDesc{
		Dimension: d3d12ResDimTexture2D, Width: uint64(w), Height: uint32(h),
		DepthOrArraySize: 1, MipLevels: 1, Format: pf, SampleCount: 1,
		Layout: d3d12TexLayoutUnknown, Flags: flags,
	}
	var clearPtr *d3d12ClearValue
	var cv d3d12ClearValue
	if flags&d3d12ResFlagAllowRenderTarget != 0 {
		cv.Format = pf
		clearPtr = &cv
	} else if flags&d3d12ResFlagAllowDepthStencil != 0 {
		cv.Format = pf
		cv.Color[0] = 1.0
		clearPtr = &cv
	}
	var res uintptr
	if hr := com8(dev, slotDevCreateCommittedResource,
		uintptr(unsafe.Pointer(&hp)), uintptr(heapFlags),
		uintptr(unsafe.Pointer(&desc)), uintptr(initState), uintptr(unsafe.Pointer(clearPtr)),
		uintptr(unsafe.Pointer(&iidID3D12Resource)), uintptr(unsafe.Pointer(&res)),
	); failed(hr) || res == 0 {
		log.Error("CreateCommittedResource failed for a 2D texture",
			"hresult", fmt.Sprintf("%#08x", uint32(hr)), "width", w, "height", h,
			"format", pf, "flags", flags, "state", initState, "shared", shared)
		return gpuTex{}
	}
	t := gpuTex{res: res, uid: nextTexUID.Add(1), w: w, h: h, fmt: pf, flags: flags, curState: initState, curLayout: initLayout}
	if shared {
		var sh uintptr
		const genericAll = 0x10000000
		if !failed(com6(dev, slotDevCreateSharedHandle, res, 0, genericAll, 0, uintptr(unsafe.Pointer(&sh)))) {
			t.sharedHandle = sh
		}
	}
	allocOrFail := func(pool *descPool, dst *uint32, kind string) bool {
		if idx := pool.allocStatic(); idx != invalidDescIdx {
			*dst = idx
			return true
		}
		log.Error("static descriptor pool exhausted while creating a texture",
			"pool", kind, "width", w, "height", h)
		if t.sharedHandle != 0 {
			procCloseHandle.Call(t.sharedHandle)
		}
		releaseCOM(t.res)
		srvPool.freeStatic(t.srvIdx)
		srvPool.freeStatic(t.uavIdx)
		rtvPool.freeStatic(t.rtvIdx)
		return false
	}
	if srvPool != nil && flags&d3d12ResFlagDenyShaderResource == 0 {
		if !allocOrFail(srvPool, &t.srvIdx, "SRV") {
			return gpuTex{}
		}
		createTexSRV(dev, res, pf, 0, compMap, srvPool.cpuAt(t.srvIdx))
	}
	if srvPool != nil && flags&d3d12ResFlagAllowUnorderedAccess != 0 {
		if !allocOrFail(srvPool, &t.uavIdx, "UAV") {
			return gpuTex{}
		}
		createTexUAV(dev, res, pf, srvPool.cpuAt(t.uavIdx))
	}
	if rtvPool != nil && flags&d3d12ResFlagAllowRenderTarget != 0 {
		if !allocOrFail(rtvPool, &t.rtvIdx, "RTV") {
			return gpuTex{}
		}
		createTexRTV(dev, res, pf, rtvPool.cpuAt(t.rtvIdx))
	}
	return t
}

func createTexSRV(dev, res uintptr, pf, plane, compMap uint32, cpuHandle uintptr) {
	if compMap == 0 {
		compMap = d3d12DefaultCompMap4
	}
	desc := d3d12SRVDesc{
		Format: pf, ViewDimension: d3d12SRVDimTexture2D, Shader4ComponentMapping: compMap,
	}
	desc.Data[0] = uint64(1) << 32 // MostDetailedMip=0, MipLevels=1
	desc.Data[1] = uint64(plane)
	com4(dev, slotDevCreateShaderResourceView, res, uintptr(unsafe.Pointer(&desc)), cpuHandle)
}

func createTexUAV(dev, res uintptr, pf uint32, cpuHandle uintptr) {
	desc := d3d12UAVDesc{Format: pf, ViewDimension: d3d12UAVDimTexture2D}
	com5(dev, slotDevCreateUnorderedAccessView, res, 0, uintptr(unsafe.Pointer(&desc)), cpuHandle)
}

func createTexRTV(dev, res uintptr, pf uint32, cpuHandle uintptr) {
	desc := d3d12RTVDesc{Format: pf, ViewDimension: d3d12RTVDimTexture2D}
	com4(dev, slotDevCreateRenderTargetView, res, uintptr(unsafe.Pointer(&desc)), cpuHandle)
}

func (s *stagedUploadStore) ensureFallbackTex(dst *gpuTex, pf uint32, val byte) gpuTex {
	if dst.res == 0 {
		s.fallbackPx = [4]byte{val, val, val, val}
		rowBytes := 4
		if pf == dxgiFormatR8Unorm {
			rowBytes = 1
		}
		*dst = s.uploadNewTex2D(pf, 1, 1, s.fallbackPx[:], 4, rowBytes, d3d12DefaultCompMap4)
	}
	return *dst
}
func (s *stagedUploadStore) ensureWhiteTex() gpuTex {
	return s.ensureFallbackTex(&s.whiteTex, dxgiFormatR8Unorm, 0xFF)
}
func (s *stagedUploadStore) ensureZeroTex() gpuTex {
	return s.ensureFallbackTex(&s.zeroTex, dxgiFormatR8G8B8A8Unorm, 0)
}

func (s *stagedUploadStore) uploadRegion(t *gpuTex, dstX, dstY, rw, rh, stride, rowBytes int, pix []byte, deferBarrier bool) bool {
	if s.cl == 0 || t.res == 0 || rw <= 0 || rh <= 0 || len(pix) == 0 {
		return false
	}
	rowPitch := (rowBytes + 255) &^ 255
	tot := uint64(rowPitch * rh)
	buf, ptr, off := s.allocStage(tot)
	if ptr == nil {
		return false
	}
	d := unsafe.Slice((*byte)(ptr), tot)
	for y := range rh {
		copy(d[y*rowPitch:y*rowPitch+rowBytes], pix[y*stride:y*stride+rowBytes])
	}
	transitionLegacy(s.cl, t.res, &t.curState, d3d12ResStateCopyDest)
	t.curLayout = d3d12BarrierLayoutCopyDest
	dstLoc := d3d12TextureCopyLocation{Resource: t.res, Type: 0}
	srcLoc := d3d12TextureCopyLocation{
		Resource: buf, Type: 1,
		Placed: d3d12PlacedSubresourceFootprint{Offset: off, Format: t.fmt, Width: uint32(rw), Height: uint32(rh), Depth: 1, RowPitch: uint32(rowPitch)},
	}
	com7(s.cl, slotCLCopyTextureRegion, uintptr(unsafe.Pointer(&dstLoc)), uintptr(dstX), uintptr(dstY), 0, uintptr(unsafe.Pointer(&srcLoc)), 0)
	if deferBarrier {
		if !t.dirtyTransfer {
			t.dirtyTransfer = true
			s.dirtyTexs = append(s.dirtyTexs, t)
		}
	} else {
		transitionLegacy(s.cl, t.res, &t.curState, d3d12ResStateAllShaderRes)
		t.curLayout = d3d12BarrierLayoutShaderResource
	}
	s.frameUploaded += tot
	s.frameCopies++
	return true
}

func (s *stagedUploadStore) uploadNewTex2D(pf uint32, w, h int, pix []byte, stride, rowBytes int, compMap uint32) gpuTex {
	t := createTex2D(s.dev, s.srvPool, nil, pf, w, h, d3d12ResFlagNone, d3d12ResStateCopyDest, d3d12BarrierLayoutCopyDest, false, compMap)
	if t.res == 0 || !s.uploadRegion(&t, 0, 0, w, h, stride, rowBytes, pix, false) {
		releaseCOM(t.res)
		s.srvPool.freeStatic(t.srvIdx)
		return gpuTex{}
	}
	return t
}

func (s *stagedUploadStore) clearTexZero(t *gpuTex, bpp int, deferBarrier bool) {
	if s.cl == 0 || t == nil || t.res == 0 || t.w <= 0 || t.h <= 0 || bpp <= 0 {
		return
	}
	finishBarrier := func() {
		if deferBarrier {
			if !t.dirtyTransfer {
				t.dirtyTransfer = true
				s.dirtyTexs = append(s.dirtyTexs, t)
			}
		} else {
			transitionLegacy(s.cl, t.res, &t.curState, d3d12ResStateAllShaderRes)
			t.curLayout = d3d12BarrierLayoutShaderResource
		}
	}
	rowPitch, chunkH := (t.w*bpp+255)&^255, min(t.h, 64)
	tot := uint64(rowPitch * chunkH)
	buf, ptr, off := s.allocStage(tot)
	if ptr == nil {
		// Never leave a freshly created COPY_DEST texture untracked on staging OOM.
		if t.curState != d3d12ResStateAllShaderRes {
			finishBarrier()
		}
		return
	}
	clear(unsafe.Slice((*byte)(ptr), tot))
	transitionLegacy(s.cl, t.res, &t.curState, d3d12ResStateCopyDest)
	t.curLayout = d3d12BarrierLayoutCopyDest
	dstLoc := d3d12TextureCopyLocation{Resource: t.res, Type: 0}
	for y := 0; y < t.h; y += chunkH {
		srcLoc := d3d12TextureCopyLocation{Resource: buf, Type: 1, Placed: d3d12PlacedSubresourceFootprint{Offset: off, Format: t.fmt, Width: uint32(t.w), Height: uint32(min(chunkH, t.h-y)), Depth: 1, RowPitch: uint32(rowPitch)}}
		com7(s.cl, slotCLCopyTextureRegion, uintptr(unsafe.Pointer(&dstLoc)), 0, uintptr(y), 0, uintptr(unsafe.Pointer(&srcLoc)), 0)
	}
	finishBarrier()
}

func (s *stagedUploadStore) EnsurePage(kind scene.AtlasKind, page atlas.PageID, width, height, bpp int, gen uint64) {
	if int(kind) >= len(s.atlasPages) || int(page) >= maxTrackedAtlasPages || width <= 0 || height <= 0 {
		return
	}
	pf := uint32(dxgiFormatR8Unorm)
	if bpp == 4 {
		pf = dxgiFormatR8G8B8A8Unorm
	}
	slot := &s.atlasPages[kind][page]
	if slot.tex.res != 0 && slot.tex.w == width && slot.tex.h == height && slot.tex.fmt == pf {
		if slot.gen != gen {
			slot.gen = gen
			s.clearTexZero(&slot.tex, bpp, true)
		}
		return
	}
	s.retireTex(slot.tex)
	t := createTex2D(s.dev, s.srvPool, nil, pf, width, height, d3d12ResFlagNone, d3d12ResStateCopyDest, d3d12BarrierLayoutCopyDest, false, d3d12DefaultCompMap4)
	t.inTexTable = true
	*slot = gpuAtlasPage{tex: t, bpp: bpp, gen: gen, byteSz: uint64(width * height * bpp)}
	if slot.tex.res != 0 {
		s.clearTexZero(&slot.tex, bpp, true)
	}
}

func (s *stagedUploadStore) UploadRect(kind scene.AtlasKind, page atlas.PageID, rect image.Rectangle, pix []byte, stride int) {
	if int(kind) >= len(s.atlasPages) || int(page) >= maxTrackedAtlasPages || rect.Empty() || len(pix) == 0 {
		return
	}
	slot := &s.atlasPages[kind][page]
	rw, rh := rect.Dx(), rect.Dy()
	rb := rw * slot.bpp
	if slot.tex.res != 0 && rb > 0 && stride >= rb && len(pix) >= (rh-1)*stride+rb {
		s.uploadRegion(&slot.tex, rect.Min.X, rect.Min.Y, rw, rh, stride, rb, pix, true)
	}
}

func (s *stagedUploadStore) ReleasePage(kind scene.AtlasKind, page atlas.PageID) {
	if int(kind) < len(s.atlasPages) && int(page) < maxTrackedAtlasPages {
		s.retireTex(s.atlasPages[kind][page].tex)
		s.atlasPages[kind][page] = gpuAtlasPage{}
	}
}

func (s *stagedUploadStore) atlasSRV(kind scene.AtlasKind, page uint16) uint32 {
	if int(kind) < len(s.atlasPages) && int(page) < maxTrackedAtlasPages && s.atlasPages[kind][page].tex.res != 0 {
		return s.atlasPages[kind][page].tex.srvIdx
	}
	return 0
}

func (s *stagedUploadStore) ensureImage(cache *gpu.ImageCache, imageID uint16, curFrame uint64) gpuTex {
	if cache == nil || imageID == 0 {
		return gpuTex{}
	}
	f := cache.Frame()
	if f == 0 {
		f = curFrame
	}
	entry, ok := cache.Get(imageID, f)
	rb := entry.Width * entry.Format.BytesPerPixel()
	if !ok || entry.Width <= 0 || entry.Height <= 0 || rb == 0 || entry.Stride < rb || len(entry.Pix) < (entry.Height-1)*entry.Stride+rb {
		return gpuTex{}
	}
	pf, compMap := [3]uint32{dxgiFormatR8G8B8A8Unorm, dxgiFormatB8G8R8A8Unorm, dxgiFormatR8Unorm}[min(int(entry.Format), 2)], uint32(d3d12DefaultCompMap4)
	if entry.Format == gpu.FormatA8 {
		compMap = d3d12R8ToA4CompMap
	}
	gt, exists := s.images[imageID]
	if exists && gt.tex.w == entry.Width && gt.tex.h == entry.Height && gt.tex.fmt == pf && gt.fmt == entry.Format && gt.gen == entry.Generation && gt.tex.res != 0 {
		if gt.ver != entry.Version {
			if s.uploadRegion(&gt.tex, 0, 0, entry.Width, entry.Height, entry.Stride, rb, entry.Pix, false) {
				gt.ver = entry.Version
			}
		}
		gt.lastUsed = curFrame
		s.images[imageID] = gt
		return gt.tex
	}
	if t := s.uploadNewTex2D(pf, entry.Width, entry.Height, entry.Pix, entry.Stride, rb, compMap); t.res != 0 {
		t.inTexTable = true
		s.retireTex(gt.tex)
		s.images[imageID] = gpuImageTex{tex: t, fmt: entry.Format, gen: entry.Generation, ver: entry.Version, lastUsed: curFrame}
		return t
	}
	return gpuTex{}
}

func (s *stagedUploadStore) lookupExternal(texID uint16) (gpuExtTex, bool) {
	if s == nil || texID == 0 {
		return gpuExtTex{}, false
	}
	ext, ok := s.extImages[texID]
	return ext, ok && ext.tex.res != 0
}

func (s *stagedUploadStore) ensureExternal(reg *gpu.TextureRegistry, texID uint16, curFrame uint64) (gpuExtTex, bool) {
	if reg == nil || texID == 0 {
		return gpuExtTex{}, false
	}
	entry, ok := reg.GetOnTimeline(s.texTimeline, texID)
	if !ok || !entry.HasCur {
		return gpuExtTex{}, false
	}
	if ext, exists := s.extImages[texID]; exists && ext.tex.res != 0 {
		if ext.gen == entry.Gen {
			ext.lastUsed = curFrame
			s.extImages[texID] = ext
			return ext, true
		}
		d := entry.Desc
		// Reuse already-opened shared ID3D12Resource + SRV when only the sync fence
		// value advanced on the exact same underlying texture (identified by non-zero
		// monotonic AuxHandle), avoiding per-frame OpenSharedHandle & descriptor churn.
		if d.Kind == gpu.ExternalHandleDXGIShared && ext.kind == d.Kind &&
			d.Handle != 0 && ext.srcHandle == d.Handle &&
			d.AuxHandle != 0 && ext.srcAuxHandle == d.AuxHandle &&
			ext.w == d.Width && ext.h == d.Height && ext.fmt == d.Format &&
			ext.cs == d.ColorSpace && ext.rng == d.Range {
			if d.BackendHint == gpu.BackendD3D12 && d.SyncFence != 0 && d.SyncValue != 0 {
				if ext.srcSyncFence == d.SyncFence && ext.syncFence != 0 {
					ext.syncVal = d.SyncValue
				} else {
					var sf uintptr
					hr := com4(s.dev, slotDevOpenSharedHandle, d.SyncFence, uintptr(unsafe.Pointer(&iidID3D12Fence)), uintptr(unsafe.Pointer(&sf)))
					if failed(hr) || sf == 0 {
						if s.gpuDev != nil {
							_ = s.gpuDev.checkDeviceLost("OpenSharedHandle(fence)", hr)
						}
						return gpuExtTex{}, false
					}
					if ext.ownedFence {
						s.retireAt(s.curFenceVal, uintptr(ext.syncFence), 0, 0, 0, 0, false)
					}
					ext.syncFence, ext.syncVal, ext.srcSyncFence, ext.ownedFence = uint64(sf), d.SyncValue, d.SyncFence, true
				}
			} else {
				if ext.ownedFence {
					s.retireAt(s.curFenceVal, uintptr(ext.syncFence), 0, 0, 0, 0, false)
				}
				ext.syncFence, ext.syncVal, ext.srcSyncFence, ext.ownedFence = 0, 0, 0, false
			}
			ext.gen = entry.Gen
			ext.lastUsed = curFrame
			s.extImages[texID] = ext
			return ext, true
		}
	}
	d := entry.Desc
	nxt := gpuExtTex{
		kind: d.Kind, w: d.Width, h: d.Height, fmt: d.Format, cs: d.ColorSpace, rng: d.Range,
		gen: entry.Gen, lastUsed: curFrame, srcHandle: d.Handle, srcAuxHandle: d.AuxHandle,
	}
	succeeded := false
	defer func() {
		if !succeeded {
			releaseCOM(nxt.tex.res)
			s.srvPool.freeStatic(nxt.tex.srvIdx)
			if nxt.texUV.res != nxt.tex.res {
				releaseCOM(nxt.texUV.res)
			}
			s.srvPool.freeStatic(nxt.texUV.srvIdx)
			if nxt.texV.res != 0 && nxt.texV.res != nxt.tex.res {
				releaseCOM(nxt.texV.res)
			}
			s.srvPool.freeStatic(nxt.texV.srvIdx)
			if nxt.ownedFence {
				releaseCOM(uintptr(nxt.syncFence))
			}
		}
	}()
	if d.BackendHint == gpu.BackendD3D12 && d.SyncFence != 0 && d.SyncValue != 0 {
		var sf uintptr
		hr := com4(s.dev, slotDevOpenSharedHandle, d.SyncFence, uintptr(unsafe.Pointer(&iidID3D12Fence)), uintptr(unsafe.Pointer(&sf)))
		if failed(hr) || sf == 0 {
			if s.gpuDev != nil {
				_ = s.gpuDev.checkDeviceLost("OpenSharedHandle(fence)", hr)
			}
			return gpuExtTex{}, false
		}
		nxt.syncFence, nxt.syncVal, nxt.srcSyncFence, nxt.ownedFence = uint64(sf), d.SyncValue, d.SyncFence, true
	}
	switch d.Kind {
	case gpu.ExternalHandleDXGIShared:
		if d.Handle == 0 || d.Format == gpu.TexFormatI420 {
			return gpuExtTex{}, false
		}
		var res uintptr
		if hr := com4(s.dev, slotDevOpenSharedHandle, d.Handle, uintptr(unsafe.Pointer(&iidID3D12Resource)), uintptr(unsafe.Pointer(&res))); failed(hr) || res == 0 {
			if s.gpuDev != nil {
				_ = s.gpuDev.checkDeviceLost("OpenSharedHandle(resource)", hr)
			}
			return gpuExtTex{}, false
		}
		rd := comGetResDesc(res)
		nxt.w, nxt.h, nxt.ownedRes = max(int(rd.Width), d.Width), max(int(rd.Height), d.Height), true
		if d.Format == gpu.TexFormatNV12 {
			ySRV, uvSRV := s.srvPool.allocStatic(), s.srvPool.allocStatic()
			if ySRV != invalidDescIdx && uvSRV != invalidDescIdx {
				createTexSRV(s.dev, res, dxgiFormatR8Unorm, 0, d3d12DefaultCompMap4, s.srvPool.cpuAt(ySRV))
				createTexSRV(s.dev, res, dxgiFormatR8G8Unorm, 1, d3d12DefaultCompMap4, s.srvPool.cpuAt(uvSRV))
				nxt.tex = gpuTex{res: res, srvIdx: ySRV, w: nxt.w, h: nxt.h, fmt: dxgiFormatR8Unorm}
				nxt.texUV = gpuTex{res: res, srvIdx: uvSRV, w: (nxt.w + 1) / 2, h: (nxt.h + 1) / 2, fmt: dxgiFormatR8G8Unorm}
			} else {
				s.srvPool.freeStatic(ySRV)
				s.srvPool.freeStatic(uvSRV)
				releaseCOM(res)
			}
		} else {
			pf := [2]uint32{dxgiFormatB8G8R8A8Unorm, dxgiFormatR8G8B8A8Unorm}[bool2Int(d.Format == gpu.TexFormatRGBA8Premul)]
			if srv := s.srvPool.allocStatic(); srv != invalidDescIdx {
				createTexSRV(s.dev, res, pf, 0, d3d12DefaultCompMap4, s.srvPool.cpuAt(srv))
				nxt.tex = gpuTex{res: res, srvIdx: srv, w: nxt.w, h: nxt.h, fmt: pf}
			} else {
				releaseCOM(res)
			}
		}
	case gpu.ExternalHandleSoftwareBuffer:
		planes, pok := gpu.CPUPlanes(&d)
		if !pok {
			return gpuExtTex{}, false
		}
		nxt.ownedRes = true
		switch d.Format {
		case gpu.TexFormatI420:
			nxt.tex = s.uploadNewTex2D(dxgiFormatR8Unorm, d.Width, d.Height, d.CPUPixels, planes.YStride, d.Width, d3d12DefaultCompMap4)
			nxt.texUV = s.uploadNewTex2D(dxgiFormatR8Unorm, planes.ChromaW, planes.ChromaH, d.CPUChroma, planes.ChromaStride, planes.ChromaW, d3d12DefaultCompMap4)
			nxt.texV = s.uploadNewTex2D(dxgiFormatR8Unorm, planes.ChromaW, planes.ChromaH, d.CPUChromaV, planes.ChromaStride, planes.ChromaW, d3d12DefaultCompMap4)
		case gpu.TexFormatNV12:
			nxt.tex = s.uploadNewTex2D(dxgiFormatR8Unorm, d.Width, d.Height, d.CPUPixels, planes.YStride, d.Width, d3d12DefaultCompMap4)
			nxt.texUV = s.uploadNewTex2D(dxgiFormatR8G8Unorm, planes.ChromaW, planes.ChromaH, d.CPUChroma, planes.ChromaStride, planes.ChromaW*2, d3d12DefaultCompMap4)
		default:
			pf := uint32(dxgiFormatR8G8B8A8Unorm)
			if d.Format == gpu.TexFormatBGRA8Premul {
				pf = dxgiFormatB8G8R8A8Unorm
			}
			nxt.tex = s.uploadNewTex2D(pf, d.Width, d.Height, d.CPUPixels, planes.YStride, d.Width*4, d3d12DefaultCompMap4)
		}
	}
	if nxt.tex.res == 0 || (nxt.fmt.IsYCbCr() && nxt.texUV.res == 0) || (nxt.fmt == gpu.TexFormatI420 && nxt.texV.res == 0) {
		return gpuExtTex{}, false
	}
	nxt.tex.inTexTable = true
	if nxt.texUV.srvIdx != 0 {
		nxt.texUV.inTexTable = true
	}
	if nxt.texV.srvIdx != 0 {
		nxt.texV.inTexTable = true
	}
	succeeded = true
	if old, exists := s.extImages[texID]; exists {
		s.retireExtTex(old)
	}
	s.extImages[texID] = nxt
	return nxt, true
}

func (s *stagedUploadStore) retireExtTex(ext gpuExtTex) {
	if ext.ownedRes {
		s.retireTex(ext.tex)
		if ext.texUV.res != ext.tex.res {
			s.retireTex(ext.texUV)
		} else {
			s.retireAt(s.curFenceVal, 0, 0, ext.texUV.srvIdx, 0, 0, ext.texUV.inTexTable)
		}
		if ext.texV.res != 0 && ext.texV.res != ext.tex.res {
			s.retireTex(ext.texV)
		}
	}
	if ext.ownedFence {
		s.retireAt(s.curFenceVal, uintptr(ext.syncFence), 0, 0, 0, 0, false)
	}
}

func (s *stagedUploadStore) sweepEvicted(cache *gpu.ImageCache, reg *gpu.TextureRegistry) {
	if cache != nil && len(s.images) > 0 && cache.EvictEpoch() != s.lastEvictEpoch {
		s.lastEvictEpoch = cache.EvictEpoch()
		for k, gt := range s.images {
			if !cache.Has(k, gt.gen) {
				s.retireTex(gt.tex)
				delete(s.images, k)
			}
		}
	}
	if reg != nil && len(s.extImages) > 0 && reg.EvictEpoch() != s.lastExtEvictEpoch {
		s.lastExtEvictEpoch = reg.EvictEpoch()
		for k, ext := range s.extImages {
			if !reg.Has(k) {
				s.retireExtTex(ext)
				delete(s.extImages, k)
			}
		}
	}
}

func (s *stagedUploadStore) destroy() {
	for _, ext := range s.extImages {
		s.retireExtTex(ext)
	}
	for i := range s.stageBuf {
		s.stageBuf[i].destroy()
	}
	s.drainRetired(0, true)
	for k := range s.atlasPages {
		for p := range s.atlasPages[k] {
			releaseCOM(s.atlasPages[k][p].tex.res)
		}
		s.atlasPages[k] = [maxTrackedAtlasPages]gpuAtlasPage{}
	}
	for _, img := range s.images {
		releaseCOM(img.tex.res)
	}
	clear(s.images)
	clear(s.extImages)
	releaseCOM(s.whiteTex.res)
	releaseCOM(s.zeroTex.res)
	s.whiteTex, s.zeroTex = gpuTex{}, gpuTex{}
	runtime.KeepAlive(s)
}

func transitionLegacy(cl, res uintptr, curState *uint32, wantState uint32) {
	if cl == 0 || res == 0 || *curState == wantState {
		return
	}
	bar := d3d12ResourceBarrier{
		Transition: d3d12ResourceTransitionBarrier{
			Resource: res, Subresource: 0xFFFFFFFF, StateBefore: *curState, StateAfter: wantState,
		},
	}
	com3(cl, slotCLResourceBarrier, 1, uintptr(unsafe.Pointer(&bar)))
	*curState = wantState
}
