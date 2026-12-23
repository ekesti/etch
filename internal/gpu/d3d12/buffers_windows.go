//go:build windows && (amd64 || arm64)

package d3d12

import (
	"fmt"
	"slices"
	"sync"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

var (
	fenceEvMu   sync.Mutex
	fenceEvPool []uintptr
)

func waitFence(fence uintptr, val uint64) {
	if fence == 0 || val == 0 {
		return
	}
	if cv := uint64(com1(fence, slotFenceGetCompletedValue)); cv >= val || cv == ^uint64(0) {
		return
	}
	fenceEvMu.Lock()
	var ev uintptr
	if n := len(fenceEvPool); n > 0 {
		ev = fenceEvPool[n-1]
		fenceEvPool = fenceEvPool[:n-1]
	}
	fenceEvMu.Unlock()
	if ev == 0 && procCreateEventW != nil {
		ev, _, _ = procCreateEventW.Call(0, 0, 0, 0)
	}
	if ev == 0 {
		for {
			cv := uint64(com1(fence, slotFenceGetCompletedValue))
			if cv >= val || cv == ^uint64(0) {
				return
			}
		}
	}
	if !failed(com3(fence, slotFenceSetEventCompletion, uintptr(val), ev)) {
		procWaitForSingleObject.Call(ev, infiniteWait)
	}
	fenceEvMu.Lock()
	if len(fenceEvPool) < 8 {
		fenceEvPool = append(fenceEvPool, ev)
		ev = 0
	}
	fenceEvMu.Unlock()
	if ev != 0 {
		procCloseHandle.Call(ev)
	}
}

func createBufferResource(dev uintptr, heapType, resFlags, initState uint32, sizeBytes uint64) (uintptr, unsafe.Pointer, error) {
	if dev == 0 {
		return 0, nil, fmt.Errorf("d3d12: nil ID3D12Device")
	}
	sizeBytes = max((sizeBytes+255)&^255, 256)
	hp := d3d12HeapProperties{Type: heapType}
	desc := d3d12ResourceDesc{
		Dimension: d3d12ResDimBuffer, Width: sizeBytes, Height: 1,
		DepthOrArraySize: 1, MipLevels: 1, SampleCount: 1,
		Layout: d3d12TexLayoutRowMajor, Flags: resFlags,
	}
	var res uintptr
	hr := com8(dev, slotDevCreateCommittedResource,
		uintptr(unsafe.Pointer(&hp)), d3d12HeapFlagNone,
		uintptr(unsafe.Pointer(&desc)), uintptr(initState), 0,
		uintptr(unsafe.Pointer(&iidID3D12Resource)), uintptr(unsafe.Pointer(&res)),
	)
	if failed(hr) || res == 0 {
		return 0, nil, hrErr("CreateCommittedResource(buffer)", hr)
	}
	var ptr unsafe.Pointer
	if heapType == d3d12HeapTypeUpload || heapType == d3d12HeapTypeReadback {
		if hr := com4(res, slotResMap, 0, 0, uintptr(unsafe.Pointer(&ptr))); failed(hr) {
			releaseCOM(res)
			return 0, nil, hrErr("ID3D12Resource::Map", hr)
		}
		if ptr == nil {
			releaseCOM(res)
			return 0, nil, fmt.Errorf("d3d12: ID3D12Resource::Map returned nil pointer")
		}
	}
	return res, ptr, nil
}

type stageCopyRec struct {
	dst    *gpuBuf
	dstOff uint64
	srcRes uintptr
	srcOff uint64
	size   uint64
}

type uploadRing struct {
	res      uintptr
	ptr      unsafe.Pointer
	capBytes uint64
	off      uint64
	extraRes []uintptr
}

func (r *uploadRing) reset(dev uintptr) {
	for _, er := range r.extraRes {
		releaseCOM(er)
	}
	r.extraRes = r.extraRes[:0]
	r.off = 0
}

func (r *uploadRing) alloc(dev uintptr, size uint64) (uintptr, unsafe.Pointer, uint64) {
	if size == 0 {
		return 0, nil, 0
	}
	aligned := (r.off + 15) &^ 15
	if r.res == 0 || aligned+size > r.capBytes {
		newCap := max(r.capBytes*2, size, 256<<10)
		res, ptr, err := createBufferResource(dev, d3d12HeapTypeUpload, d3d12ResFlagNone, d3d12ResStateGenericRead, newCap)
		if err != nil || res == 0 || ptr == nil {
			return 0, nil, 0
		}
		if r.res != 0 {
			r.extraRes = append(r.extraRes, r.res)
		}
		r.res, r.ptr, r.capBytes, r.off = res, ptr, newCap, 0
		aligned = 0
	}
	r.off = aligned + size
	return r.res, unsafe.Add(r.ptr, aligned), aligned
}

func (r *uploadRing) destroy() {
	for _, er := range r.extraRes {
		releaseCOM(er)
	}
	r.extraRes = nil
	releaseCOM(r.res)
	r.res, r.ptr, r.capBytes, r.off = 0, nil, 0, 0
}

type gpuBuf struct {
	res           uintptr
	ptr           unsafe.Pointer
	capBytes      uint64
	stride        uint32
	elemCount     uint32
	stagedDefault bool
	gpuOnly       bool
	isUAV         bool
	inFlushBatch  bool
	curState      uint32
}

func (b *gpuBuf) ensure(dev uintptr, needBytes uint64, stride uint32) (grew, ok bool) {
	needBytes = max(needBytes, 256)
	wantStride := max(stride, 4)
	if b.res != 0 && b.capBytes >= needBytes {
		b.stride = wantStride
		return false, true
	}
	prevCap := b.capBytes
	doubled := ^uint64(0)
	if prevCap <= ^uint64(0)/2 {
		doubled = prevCap * 2
	}
	newCap := max(doubled, needBytes, 4096)
	flags := uint32(d3d12ResFlagNone)
	if b.isUAV {
		flags = d3d12ResFlagAllowUnorderedAccess
	}
	switch {
	case b.gpuOnly, b.stagedDefault:
		// DEFAULT VRAM buffer: staged on demand through frameSlot.stage linear upload ring.
		res, _, err := createBufferResource(dev, d3d12HeapTypeDefault, flags, d3d12ResStateCommon, newCap)
		if err != nil || res == 0 {
			return false, false
		}
		b.destroy()
		b.res, b.ptr, b.capBytes, b.stride, b.curState = res, nil, newCap, wantStride, d3d12ResStateCommon
	default:
		res, ptr, err := createBufferResource(dev, d3d12HeapTypeUpload, d3d12ResFlagNone, d3d12ResStateGenericRead, newCap)
		if err != nil || res == 0 || ptr == nil {
			if res != 0 {
				releaseCOM(res)
			}
			return false, false
		}
		b.destroy()
		b.res, b.ptr, b.capBytes, b.stride, b.curState = res, ptr, newCap, wantStride, d3d12ResStateGenericRead
	}
	return true, true
}

func (b *gpuBuf) destroy() {
	releaseCOM(b.res)
	b.res, b.ptr, b.capBytes, b.inFlushBatch = 0, nil, 0, false
}

func uploadSlice[T any](dev uintptr, slot *frameSlot, b *gpuBuf, stride uint32, s []T) (uint64, bool) {
	if len(s) == 0 {
		if _, ok := b.ensure(dev, 256, stride); !ok || b.res == 0 {
			return 0, false
		}
		b.elemCount = 1
		return 0, true
	}
	var z T
	bytes := uint64(len(s)) * uint64(unsafe.Sizeof(z))
	if _, ok := b.ensure(dev, bytes, stride); !ok || b.res == 0 || b.capBytes < bytes {
		return 0, false
	}
	b.elemCount = uint32(len(s))
	if b.stagedDefault || b.gpuOnly {
		srcRes, ptr, srcOff := slot.stage.alloc(dev, bytes)
		if ptr == nil {
			return 0, false
		}
		copy(unsafe.Slice((*byte)(ptr), bytes), unsafe.Slice((*byte)(unsafe.Pointer(&s[0])), bytes))
		slot.stageCopies = append(slot.stageCopies, stageCopyRec{
			dst: b, dstOff: 0, srcRes: srcRes, srcOff: srcOff, size: bytes,
		})
		return bytes, true
	}
	if b.ptr == nil {
		return 0, false
	}
	copy(unsafe.Slice((*byte)(b.ptr), bytes), unsafe.Slice((*byte)(unsafe.Pointer(&s[0])), bytes))
	return bytes, true
}

func uploadSliceRanges[T any](dev uintptr, slot *frameSlot, b *gpuBuf, stride uint32, s []T, ranges []scene.PoolRange) (uint64, bool) {
	if len(s) == 0 || len(ranges) == 0 {
		return 0, true
	}
	var z T
	sz := uint64(unsafe.Sizeof(z))
	needBytes := uint64(len(s)) * sz
	if b.res == 0 || (!b.stagedDefault && !b.gpuOnly && b.ptr == nil) || b.capBytes < needBytes {
		return uploadSlice(dev, slot, b, stride, s)
	}
	if uint32(len(s)) > b.elemCount {
		b.elemCount = uint32(len(s))
	}
	var uploaded uint64
	if b.stagedDefault || b.gpuOnly {
		for _, rg := range ranges {
			start := int(rg.Start)
			end := min(start+int(rg.Count), len(s))
			if start < 0 || start >= end {
				continue
			}
			bytes := uint64(end-start) * sz
			srcRes, ptr, srcOff := slot.stage.alloc(dev, bytes)
			if ptr == nil {
				return uploaded, false
			}
			copy(unsafe.Slice((*byte)(ptr), bytes), unsafe.Slice((*byte)(unsafe.Pointer(&s[start])), bytes))
			slot.stageCopies = append(slot.stageCopies, stageCopyRec{
				dst: b, dstOff: uint64(start) * sz, srcRes: srcRes, srcOff: srcOff, size: bytes,
			})
			uploaded += bytes
		}
		return uploaded, true
	}
	dst := unsafe.Slice((*T)(b.ptr), len(s))
	for _, rg := range ranges {
		start := int(rg.Start)
		end := min(start+int(rg.Count), len(s))
		if start < 0 || start >= end {
			continue
		}
		copy(dst[start:end], s[start:end])
		uploaded += uint64(end-start) * sz
	}
	return uploaded, true
}

func patchSlice[T any](dev uintptr, slot *frameSlot, b *gpuBuf, s []T, indices []uint32) (uint64, bool) {
	if len(indices) == 0 || len(s) == 0 {
		return 0, true
	}
	var z T
	sz := uint64(unsafe.Sizeof(z))
	if b.res == 0 || b.capBytes < uint64(len(s))*sz {
		return 0, false
	}
	if b.stagedDefault || b.gpuOnly {
		slot.patchScratch = slot.patchScratch[:0]
		for _, idx := range indices {
			if int(idx) < len(s) {
				slot.patchScratch = append(slot.patchScratch, idx)
			}
		}
		if len(slot.patchScratch) == 0 {
			return 0, true
		}
		if len(slot.patchScratch) > 1 {
			slices.Sort(slot.patchScratch)
		}
		var uploaded uint64
		allocOK := true
		flushRun := func(runStart, runEnd uint32) {
			if !allocOK {
				return
			}
			bytes := uint64(runEnd-runStart) * sz
			srcRes, ptr, srcOff := slot.stage.alloc(dev, bytes)
			if ptr == nil {
				allocOK = false
				return
			}
			copy(unsafe.Slice((*byte)(ptr), bytes), unsafe.Slice((*byte)(unsafe.Pointer(&s[runStart])), bytes))
			slot.stageCopies = append(slot.stageCopies, stageCopyRec{
				dst: b, dstOff: uint64(runStart) * sz, srcRes: srcRes, srcOff: srcOff, size: bytes,
			})
			uploaded += bytes
		}
		runStart := slot.patchScratch[0]
		runEnd := runStart + 1
		for _, idx := range slot.patchScratch[1:] {
			if idx < runEnd {
				continue
			}
			if idx == runEnd {
				runEnd++
				continue
			}
			flushRun(runStart, runEnd)
			runStart, runEnd = idx, idx+1
		}
		flushRun(runStart, runEnd)
		return uploaded, allocOK
	}
	if b.ptr == nil {
		return 0, false
	}
	dst, uploaded := unsafe.Slice((*T)(b.ptr), len(s)), uint64(0)
	for _, idx := range indices {
		if i := int(idx); i < len(s) {
			dst[i] = s[i]
			uploaded += sz
		}
	}
	return uploaded, true
}

type cbvRing struct {
	res      uintptr
	ptr      unsafe.Pointer
	gpuVA    uint64
	capBytes uint64
	off      uint64
	extraRes []uintptr
}

func (r *cbvRing) reset(dev uintptr) {
	for _, er := range r.extraRes {
		releaseCOM(er)
	}
	r.extraRes = r.extraRes[:0]
	if r.res == 0 {
		res, ptr, err := createBufferResource(dev, d3d12HeapTypeUpload, d3d12ResFlagNone, d3d12ResStateGenericRead, 64<<10)
		if err == nil && res != 0 && ptr != nil {
			r.res, r.ptr, r.capBytes = res, ptr, 64<<10
			r.gpuVA = uint64(com1(res, slotResGetGPUVirtualAddr))
		}
	}
	r.off = 0
}

func (r *cbvRing) allocWrite(dev uintptr, src unsafe.Pointer, sz uintptr) (uint64, bool) {
	aligned := uint64((sz + cbvAlignBytes - 1) &^ (cbvAlignBytes - 1))
	if r.res == 0 || r.ptr == nil || r.off+aligned > r.capBytes {
		doubled := ^uint64(0)
		if r.capBytes <= ^uint64(0)/2 {
			doubled = r.capBytes * 2
		}
		newCap := max(doubled, aligned, 64<<10)
		res, ptr, err := createBufferResource(dev, d3d12HeapTypeUpload, d3d12ResFlagNone, d3d12ResStateGenericRead, newCap)
		if err != nil || res == 0 || ptr == nil {
			if res != 0 {
				releaseCOM(res)
			}
			return 0, false
		}
		if r.res != 0 {
			r.extraRes = append(r.extraRes, r.res)
		}
		r.res, r.ptr, r.capBytes, r.off = res, ptr, newCap, 0
		r.gpuVA = uint64(com1(res, slotResGetGPUVirtualAddr))
	}
	if r.ptr == nil || r.off+aligned > r.capBytes {
		return 0, false
	}
	copy(unsafe.Slice((*byte)(unsafe.Add(r.ptr, r.off)), sz), unsafe.Slice((*byte)(src), sz))
	va := r.gpuVA + r.off
	r.off += aligned
	return va, true
}

func (r *cbvRing) destroy() {
	for _, er := range r.extraRes {
		releaseCOM(er)
	}
	r.extraRes = nil
	releaseCOM(r.res)
	r.res, r.ptr, r.gpuVA, r.capBytes, r.off = 0, nil, 0, 0, 0
}

type frameSlot struct {
	alloc    uintptr
	fenceVal uint64
	upload   gpu.SceneSlotState
	cbv      cbvRing
	stage    uploadRing

	stageCopies  []stageCopyRec
	patchScratch []uint32

	items, bounds, xforms, clips, params, glyphInsts, glyphMetrics gpuBuf
	curveShapes, curveSegs, curveBands, curveIndices               gpuBuf
	brushes, gradStops, dirtyRects, spans, chunks                  gpuBuf
	texSlotMap, texMetas                                           gpuBuf
	cullCounts, cullOffsets, visAllIds, visOpqIds, indArgs         gpuBuf
	texSlotShadow                                                  [65536]uint16
	texSlotClear                                                   []uint16

	descInited        bool
	lastSRVRes        [heapFrameSRVCount]uintptr
	lastSRVCnt        [heapFrameSRVCount]uint32
	lastUAVRes        [heapFrameUAVCount]uintptr
	lastUAVCap        [heapFrameUAVCount]uint64
	lastTexTable      [maxTexTableSlots]uint32
	lastTexTableEpoch uint64
}

func (s *frameSlot) allBufs() [23]*gpuBuf {
	return [23]*gpuBuf{
		&s.items, &s.bounds, &s.xforms, &s.clips, &s.params, &s.glyphInsts, &s.glyphMetrics,
		&s.curveShapes, &s.curveSegs, &s.curveBands, &s.curveIndices,
		&s.brushes, &s.gradStops, &s.dirtyRects, &s.spans, &s.chunks,
		&s.texSlotMap, &s.texMetas,
		&s.cullCounts, &s.cullOffsets, &s.visAllIds, &s.visOpqIds, &s.indArgs,
	}
}

func (s *frameSlot) init(dev uintptr, isUMA bool) error {
	if hr := com4(dev, slotDevCreateCommandAllocator, d3d12CmdListTypeDirect, uintptr(unsafe.Pointer(&iidID3D12CommandAllocator)), uintptr(unsafe.Pointer(&s.alloc))); failed(hr) {
		return hrErr("CreateCommandAllocator", hr)
	}
	s.cullCounts.isUAV = true
	s.cullOffsets.isUAV = true
	s.visAllIds.isUAV = true
	s.visOpqIds.isUAV = true
	s.indArgs.isUAV = true
	for i, b := range s.allBufs() {
		if i >= 18 { // GPU-written UAV pools live in DEFAULT VRAM without eager UPLOAD staging buffers
			b.gpuOnly = true
		} else if !isUMA && i <= 12 { // Hot scene pools (items..gradStops) live in DEFAULT VRAM on discrete GPUs, staged via slot.stage ring
			b.stagedDefault = true
		}
	}
	return nil
}

func (s *frameSlot) invalidateDescriptors() {
	s.descInited = false
	clear(s.lastSRVRes[:])
	clear(s.lastSRVCnt[:])
	clear(s.lastUAVRes[:])
	clear(s.lastUAVCap[:])
	clear(s.lastTexTable[:])
	s.lastTexTableEpoch = 0
}

func (s *frameSlot) ensureAllStatic(dev uintptr) bool {
	strides := [23]uint32{
		64, 32, 112, 48, 32, 8, 32,
		32, 32, 8, 4,
		64, 32, 16, uint32(unsafe.Sizeof(spanDescGPU{})), 16,
		4, 32,
		4, 4, 4, 4, uint32(unsafe.Sizeof(indirectCmdArgsGPU{})),
	}
	for i, b := range s.allBufs() {
		if b.res == 0 {
			if _, ok := b.ensure(dev, 256, strides[i]); !ok || b.res == 0 {
				return false
			}
			b.elemCount = 1
			s.upload.Invalidate()
		}
	}
	if s.texSlotMap.capBytes < 65536*2 {
		if _, ok := s.texSlotMap.ensure(dev, 65536*2, 4); !ok || s.texSlotMap.res == 0 || s.texSlotMap.ptr == nil {
			return false
		}
		clear(unsafe.Slice((*byte)(s.texSlotMap.ptr), 65536*2))
	}
	s.texSlotMap.elemCount = 65536 * 2 / 4
	if s.texMetas.capBytes < 64*32 {
		if _, ok := s.texMetas.ensure(dev, 64*32, 32); !ok || s.texMetas.res == 0 || s.texMetas.ptr == nil {
			return false
		}
	}
	s.texMetas.elemCount = 64
	return true
}

func (s *frameSlot) writeDescriptors(dev uintptr, heapCPU uint64, inc uint32, slotIdx int) {
	s.writeDescriptorsAt(dev, heapCPU, inc, uint32(slotIdx*heapOffCountPerSlot), false)
}

func (s *frameSlot) writeDescriptorsForce(dev uintptr, heapCPU uint64, inc uint32, base uint32) {
	s.writeDescriptorsAt(dev, heapCPU, inc, base, true)
}

func (s *frameSlot) writeDescriptorsAt(dev uintptr, heapCPU uint64, inc uint32, base uint32, force bool) {
	srvBuf := func(off int, b *gpuBuf) {
		if b.res == 0 {
			return
		}
		cnt := max(b.elemCount, 1)
		if uint64(cnt)*uint64(b.stride) > b.capBytes {
			cnt = max(uint32(b.capBytes/uint64(b.stride)), 1)
		}
		if !force && s.descInited && s.lastSRVRes[off] == b.res && s.lastSRVCnt[off] == cnt {
			return
		}
		desc := d3d12SRVDesc{
			ViewDimension:           d3d12SRVDimBuffer,
			Shader4ComponentMapping: d3d12DefaultCompMap4,
		}
		desc.Data[1] = uint64(cnt) | (uint64(b.stride) << 32)
		h := uintptr(heapCPU + uint64(base+uint32(off))*uint64(inc))
		com4(dev, slotDevCreateShaderResourceView, b.res, uintptr(unsafe.Pointer(&desc)), h)
		if !force {
			s.lastSRVRes[off] = b.res
			s.lastSRVCnt[off] = cnt
		}
	}
	uavBuf := func(i, off int, b *gpuBuf) {
		if b.res == 0 {
			return
		}
		if !force && s.descInited && s.lastUAVRes[i] == b.res && s.lastUAVCap[i] == b.capBytes {
			return
		}
		cnt := max(uint32(b.capBytes/uint64(b.stride)), 1)
		desc := d3d12UAVDesc{ViewDimension: d3d12UAVDimBuffer}
		desc.Data[1] = uint64(cnt) | (uint64(b.stride) << 32)
		h := uintptr(heapCPU + uint64(base+uint32(off))*uint64(inc))
		com5(dev, slotDevCreateUnorderedAccessView, b.res, 0, uintptr(unsafe.Pointer(&desc)), h)
		if !force {
			s.lastUAVRes[i] = b.res
			s.lastUAVCap[i] = b.capBytes
		}
	}
	rawBuf := func(off int, b *gpuBuf) {
		if b.res == 0 {
			return
		}
		cnt := max(b.elemCount, 1)
		if uint64(cnt)*uint64(b.stride) > b.capBytes {
			cnt = max(uint32(b.capBytes/uint64(b.stride)), 1)
		}
		numDwords := max(uint32((uint64(cnt)*uint64(b.stride))/4), 1)
		if !force && s.descInited && s.lastSRVRes[off] == b.res && s.lastSRVCnt[off] == numDwords {
			return
		}
		desc := d3d12SRVDesc{
			Format:                  dxgiFormatR32Typeless,
			ViewDimension:           d3d12SRVDimBuffer,
			Shader4ComponentMapping: d3d12DefaultCompMap4,
		}
		desc.Data[1] = uint64(numDwords)
		desc.Data[2] = 1 // D3D12_BUFFER_SRV_FLAG_RAW
		h := uintptr(heapCPU + uint64(base+uint32(off))*uint64(inc))
		com4(dev, slotDevCreateShaderResourceView, b.res, uintptr(unsafe.Pointer(&desc)), h)
		if !force {
			s.lastSRVRes[off] = b.res
			s.lastSRVCnt[off] = numDwords
		}
	}
	for off, b := range [22]*gpuBuf{
		&s.items, &s.bounds, &s.xforms, &s.clips, &s.params, &s.glyphInsts, &s.glyphMetrics,
		&s.curveShapes, &s.curveSegs, &s.curveBands, &s.curveIndices, &s.brushes, &s.gradStops,
		&s.texSlotMap, &s.texMetas, &s.visAllIds, &s.visOpqIds, &s.dirtyRects, &s.spans, &s.chunks,
		&s.cullCounts, &s.cullOffsets,
	} {
		srvBuf(off, b)
	}
	rawBuf(heapOffXformsRawSRV, &s.xforms)
	rawBuf(heapOffClipsRawSRV, &s.clips)
	for i, b := range [heapFrameUAVCount]*gpuBuf{&s.cullCounts, &s.cullOffsets, &s.visAllIds, &s.visOpqIds, &s.indArgs} {
		uavBuf(i, heapOffCullCountsUAV+i, b)
	}
	if !force {
		s.descInited = true
	}
}

func (s *frameSlot) destroy() {
	for _, b := range s.allBufs() {
		b.destroy()
	}
	s.cbv.destroy()
	s.stage.destroy()
	s.stageCopies = nil
	s.patchScratch = nil
	s.invalidateDescriptors()
	releaseCOM(s.alloc)
	s.alloc = 0
}

type descPool struct {
	heap               uintptr
	cpuStart, gpuStart uint64
	inc                uint32
	cap                uint32
	staticStart        uint32
	staticEnd          uint32
	staticNext         uint32
	dynStart           uint32
	dynPerSlot         uint32
	dyn                uint32
	dynLimit           uint32
	freeStatics        []uint32
	staticReuseEpoch   uint64
	texTableReuseEpoch uint64
}

func newDescPool(dev uintptr, heapType, count uint32, shaderVis bool, staticStart, staticEnd, dynSlots uint32) (*descPool, error) {
	flags := uint32(d3d12DescHeapFlagNone)
	if shaderVis {
		flags = d3d12DescHeapFlagShaderVis
	}
	desc := d3d12DescriptorHeapDesc{Type: heapType, NumDescriptors: count, Flags: flags}
	var heap uintptr
	if hr := com4(dev, slotDevCreateDescriptorHeap, uintptr(unsafe.Pointer(&desc)), uintptr(unsafe.Pointer(&iidID3D12DescriptorHeap)), uintptr(unsafe.Pointer(&heap))); failed(hr) || heap == 0 {
		return nil, hrErr("CreateDescriptorHeap", hr)
	}
	inc := uint32(com2(dev, slotDevGetDescHandleIncrementSize, uintptr(heapType)))
	cpuStart := comGetCPUOrGPUHandle(heap, slotHeapGetCPUStart)
	var gpuStart uint64
	if shaderVis {
		gpuStart = comGetCPUOrGPUHandle(heap, slotHeapGetGPUStart)
	}
	staticEnd = min(staticEnd, count)
	staticStart = min(staticStart, staticEnd)
	var dynPer uint32
	if dynSlots > 0 && count > staticEnd {
		dynPer = (count - staticEnd) / dynSlots
	}
	return &descPool{
		heap: heap, cpuStart: cpuStart, gpuStart: gpuStart, inc: inc, cap: count,
		staticStart: staticStart, staticEnd: staticEnd, staticNext: staticStart,
		dynStart: staticEnd, dynPerSlot: dynPer, dyn: staticEnd, dynLimit: staticEnd + dynPer,
	}, nil
}

func (p *descPool) cpuAt(idx uint32) uintptr {
	return uintptr(p.cpuStart + uint64(idx)*uint64(p.inc))
}
func (p *descPool) gpuAt(idx uint32) uint64 {
	return p.gpuStart + uint64(idx)*uint64(p.inc)
}

const invalidDescIdx = ^uint32(0)

func (p *descPool) allocStatic() uint32 {
	if p == nil {
		return invalidDescIdx
	}
	if n := len(p.freeStatics); n > 0 {
		idx := p.freeStatics[n-1]
		p.freeStatics = p.freeStatics[:n-1]
		return idx
	}
	if p.staticNext >= p.staticEnd {
		return invalidDescIdx
	}
	idx := p.staticNext
	p.staticNext++
	return idx
}
func (p *descPool) freeStatic(idx uint32) {
	p.freeStaticEx(idx, true)
}
func (p *descPool) freeStaticEx(idx uint32, affectsTexTable bool) {
	if p != nil && idx != 0 && idx != invalidDescIdx && idx >= p.staticStart && idx < p.staticEnd {
		p.freeStatics = append(p.freeStatics, idx)
		p.staticReuseEpoch++
		if affectsTexTable {
			p.texTableReuseEpoch++
		}
	}
}
func (p *descPool) resetDynSlot(slotIdx int) {
	if p.dynPerSlot == 0 {
		p.dyn, p.dynLimit = p.dynStart, p.cap
		return
	}
	base := p.dynStart + uint32(slotIdx)*p.dynPerSlot
	p.dyn, p.dynLimit = base, min(base+p.dynPerSlot, p.cap)
}
func (p *descPool) allocDyn(n uint32) (uint32, bool) {
	if p == nil || n > p.dynLimit-p.dyn {
		return invalidDescIdx, false
	}
	idx := p.dyn
	p.dyn += n
	return idx, true
}
func (p *descPool) destroy() {
	releaseCOM(p.heap)
	p.heap = 0
}
