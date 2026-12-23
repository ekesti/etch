//go:build (linux || darwin) && !android && (amd64 || arm64)

package vulkan

import (
	"slices"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

const (
	maxInFlight, maxTrackedAtlasPages, maxAtlasPagesPerKind, maxBoundTextures = 3, 64, 16, 48
	atlasTexSlotCount                                                         = 3 * maxAtlasPagesPerKind
	maxTexSlots                                                               = atlasTexSlotCount + maxBoundTextures
	defaultStagingBytes, maxIdleStagingBytes                                  = 256 << 10, 256 << 10
)

type (
	vkBufferMem struct {
		buf, mem, capBytes uint64
		ptr                unsafe.Pointer
		devLocal           bool
	}
	frameUniformsGPU struct {
		ItemCount, SpanCount                                 uint32
		VPW, VPH, Scale                                      float32
		DirtyRectCount, Reserved0, ChunkCount                uint32
		OriginX, OriginY, TargetW, TargetH, DstOffX, DstOffY float32
		BackdropCount, SceneFlags                            uint32
	}
	spanDescGPU struct {
		FirstItem, ItemCount, ChunkStart, ChunkCount uint32
		CullRect                                     [4]float32
	}
	spanChunkGPU struct{ FirstItem, ItemCount, SpanIdx, CullDomain uint32 }
	texMetaGPU   struct {
		TexIdx, UVTexIdx, Flags, VTexIdx uint32
		ROIRect                          [4]float32
	}
	groupOpUniformsGPU struct {
		Rect, AtlasRect, MaskRect, ColorFilter      [4]float32
		VPW, VPH, Alpha                             float32
		BlendMode, MaskMode, DstOffX, DstOffY, PadU uint32
		ScratchW, ScratchH, EffectPad, Pad0         float32
	}
	blurParamsGPU struct {
		ROIOriginPx, SrcSizePx, DstSizePx [2]int32
		RadiusPx, ProgStartFrac           float32
		CopyROI                           [4]float32
		LayerBounds                       [4]float32
		ProgDir                           [2]float32
		SigmaScale                        float32
		Pad1                              uint32
	}
	extRetireRec struct {
		id  uint16
		gen uint32
	}
	frameSlot struct {
		cmdPool                                          vkCommandPool
		cmd                                              vkCommandBuffer
		submitVal                                        uint64
		stageOff                                         uint64
		sceneDS                                          vkDescriptorSet
		sceneDirty                                       bool
		stageBuf                                         vkBufferMem
		retiredStage                                     []vkBufferMem
		pendingExtRetires                                []extRetireRec
		copyRegion                                       vkBufferCopy
		copyRegions                                      []vkBufferCopy
		patchScratch                                     []uint32
		items, bounds, xforms, clips, params, glyphInsts vkBufferMem
		glyphMetrics, curveShapes, curveSegs, curveBands vkBufferMem
		curveIndices, brushes, gradStops, dirtyRects     vkBufferMem
		spans, chunks, texSlotMap, texMetas, cullCounts  vkBufferMem
		cullOffsets, visAllIds, visOpqIds, indArgs       vkBufferMem
		texSlotClear                                     []uint16
		upload                                           gpu.SceneSlotState
	}
)

func (b *vkBufferMem) ensure(d *Device, need uint64, usage, pref uint32) (grew, ok bool) {
	return b.ensureMem(d, need, usage, vkMemoryPropertyHostVisibleBit|vkMemoryPropertyHostCoherentBit, pref, true)
}
func (b *vkBufferMem) ensureDevicePool(d *Device, need uint64, usage uint32) (grew, ok bool) {
	if d != nil && d.hasReBAR {
		return b.ensureMem(d, need, usage|vkBufferUsageTransferDstBit, vkMemoryPropertyDeviceLocalBit|vkMemoryPropertyHostVisibleBit|vkMemoryPropertyHostCoherentBit, 0, true)
	}
	return b.ensureMem(d, need, usage|vkBufferUsageTransferDstBit, vkMemoryPropertyDeviceLocalBit, 0, false)
}
func (b *vkBufferMem) ensureDeviceLocal(d *Device, need uint64, usage uint32) (grew, ok bool) {
	return b.ensureMem(d, need, usage, vkMemoryPropertyDeviceLocalBit, 0, false)
}

func (b *vkBufferMem) ensureMem(d *Device, needBytes uint64, usage, reqProps, prefProps uint32, mapHost bool) (grew, ok bool) {
	if needBytes = max(needBytes, 64); b.buf != 0 && b.capBytes >= needBytes {
		return false, true
	}
	if d == nil || d.dev == 0 {
		return false, false
	}
	doubled := ^uint64(0)
	if b.capBytes <= ^uint64(0)/2 {
		doubled = b.capBytes * 2
	}
	newCap := max(doubled, needBytes, 4096)
	var nb vkBufferMem
	bci := vkBufferCreateInfo{vkStructureTypeBufferCreateInfo, 0, 0, newCap, u64(usage, 0), 0, 0}
	if vkCall4(d.dp.createBuffer, d.dev, uintptr(unsafe.Pointer(&bci)), 0, uintptr(unsafe.Pointer(&nb.buf))) != vkSuccess || nb.buf == 0 {
		return false, false
	}
	var req vkMemoryRequirements
	vkCall3(d.dp.getBufferMemoryReqs, d.dev, uintptr(nb.buf), uintptr(unsafe.Pointer(&req)))
	memIdx, props, found := d.findMemoryType(req.MemoryTypeBits, reqProps, prefProps)
	if !found && !mapHost {
		memIdx, props, found = d.findMemoryType(req.MemoryTypeBits, 0, reqProps)
	}
	if found {
		nb.mem = d.allocMem(req.Size, memIdx, 0)
	}
	if nb.mem == 0 || vkCall4(d.dp.bindBufferMemory, d.dev, uintptr(nb.buf), uintptr(nb.mem), 0) != vkSuccess ||
		(mapHost && (vkCall6(d.dp.mapMemory, d.dev, uintptr(nb.mem), 0, uintptr(newCap), 0, uintptr(unsafe.Pointer(&nb.ptr))) != vkSuccess || nb.ptr == nil)) {
		d.destroyHandles(d.dp.destroyBuffer, nb.buf)
		d.destroyHandles(d.dp.freeMemory, nb.mem)
		return false, false
	}
	b.destroy(d)
	nb.capBytes, nb.devLocal = newCap, (props&vkMemoryPropertyDeviceLocalBit) != 0
	*b = nb
	return true, true
}

func (b *vkBufferMem) destroy(d *Device) {
	if d != nil && d.dev != 0 {
		if b.ptr != nil && b.mem != 0 {
			vkCall2NoPtr(d.dp.unmapMemory, d.dev, uintptr(b.mem))
		}
		d.destroyHandles(d.dp.destroyBuffer, b.buf)
		d.destroyHandles(d.dp.freeMemory, b.mem)
	}
	*b = vkBufferMem{}
}

// Scene storage-buffer bindings (set 0). Binding 13 is retired: the GPU
// cs_scatter_patch kernel and its PatchRec buffer were removed when the CPU
// pools became the single PatchRec authority (gfx/scene/gpuscene.go contract).
const (
	bindItems, bindBounds, bindXforms, bindClips, bindParams, bindGlyphInsts       = 0, 1, 2, 3, 4, 5
	bindGlyphMetrics, bindCurveShapes, bindCurveSegs, bindCurveBands, bindCurveIdx = 6, 7, 8, 9, 10
	bindBrushes, bindGradStops, bindDirtyRects, bindSpans, bindChunks              = 11, 12, 14, 15, 16
	bindTexSlotMap, bindTexMetas, bindCullCounts, bindCullOffsets                  = 17, 18, 19, 20
	bindVisAll, bindVisOpq, bindIndArgs                                            = 21, 22, 23
	sceneBufCount                                                                  = 23
)

// sceneBindings lists the binding index of each allBufs() entry, in order.
var sceneBindings = [sceneBufCount]uint32{
	bindItems, bindBounds, bindXforms, bindClips, bindParams, bindGlyphInsts, bindGlyphMetrics, bindCurveShapes,
	bindCurveSegs, bindCurveBands, bindCurveIdx, bindBrushes, bindGradStops, bindDirtyRects, bindSpans,
	bindChunks, bindTexSlotMap, bindTexMetas, bindCullCounts, bindCullOffsets, bindVisAll, bindVisOpq, bindIndArgs,
}

func (s *frameSlot) allBufs() [sceneBufCount]*vkBufferMem {
	return [sceneBufCount]*vkBufferMem{
		&s.items, &s.bounds, &s.xforms, &s.clips, &s.params, &s.glyphInsts, &s.glyphMetrics, &s.curveShapes,
		&s.curveSegs, &s.curveBands, &s.curveIndices, &s.brushes, &s.gradStops, &s.dirtyRects, &s.spans,
		&s.chunks, &s.texSlotMap, &s.texMetas, &s.cullCounts, &s.cullOffsets, &s.visAllIds, &s.visOpqIds, &s.indArgs,
	}
}

func (s *frameSlot) ensureAllStatic(d *Device) bool {
	s.stageOff = 0
	for i := range s.retiredStage {
		s.retiredStage[i].destroy(d)
	}
	s.retiredStage = s.retiredStage[:0]
	for i, b := range s.allBufs() {
		if b.buf != 0 {
			continue
		}
		bind := sceneBindings[i]
		u := uint32(vkBufferUsageStorageBufferBit) | uint32(bool2Int(bind == bindIndArgs))*vkBufferUsageIndirectBufferBit
		var ok bool
		switch bind {
		case bindCullCounts, bindCullOffsets, bindIndArgs:
			_, ok = b.ensureDeviceLocal(d, 64, u|vkBufferUsageTransferDstBit)
		case bindTexSlotMap, bindTexMetas:
			sz := [2]uint64{65536 * 2, 64 * 32}[bool2Int(bind == bindTexMetas)]
			var grew bool
			grew, ok = b.ensure(d, sz, u, vkMemoryPropertyDeviceLocalBit)
			if ok && grew && bind == bindTexSlotMap && b.ptr != nil {
				clear(unsafe.Slice((*byte)(b.ptr), sz))
			}
		default:
			_, ok = b.ensureDevicePool(d, 64, u)
		}
		if !ok || b.buf == 0 {
			return false
		}
		s.sceneDirty = true
		s.upload.Invalidate()
	}
	return s.texSlotMap.ptr != nil && s.texSlotMap.capBytes >= 65536*2 && s.texMetas.ptr != nil && s.texMetas.capBytes >= 64*32
}

func (s *frameSlot) uploadSlice(d *Device, cmd vkCommandBuffer, b *vkBufferMem, usage uint32, src unsafe.Pointer, bytes uint64) (uint64, bool) {
	if bytes == 0 || src == nil {
		if b.buf == 0 {
			grew, ok := b.ensureDevicePool(d, 64, usage)
			if !ok || b.buf == 0 {
				return 0, false
			}
			if grew {
				s.sceneDirty = true
			}
		}
		return 0, true
	}
	grew, ok := b.ensureDevicePool(d, bytes, usage)
	if !ok || b.buf == 0 || b.capBytes < bytes {
		return 0, false
	}
	if grew {
		s.sceneDirty = true
	}
	if b.ptr != nil {
		copy(unsafe.Slice((*byte)(b.ptr), bytes), unsafe.Slice((*byte)(src), bytes))
		return bytes, true
	}
	off, stageOK := s.ensureStageSpace(d, bytes)
	if !stageOK {
		return 0, false
	}
	copy(unsafe.Slice((*byte)(unsafe.Add(s.stageBuf.ptr, off)), bytes), unsafe.Slice((*byte)(src), bytes))
	s.stageOff, s.copyRegion = off+bytes, vkBufferCopy{off, 0, bytes}
	vkCall5(d.dp.cmdCopyBuffer, cmd, uintptr(s.stageBuf.buf), uintptr(b.buf), 1, uintptr(unsafe.Pointer(&s.copyRegion)))
	return bytes, true
}

func uploadHostSlice[T any](d *Device, cmd vkCommandBuffer, slot *frameSlot, b *vkBufferMem, s []T) (uint64, bool) {
	if len(s) == 0 {
		return slot.uploadSlice(d, cmd, b, vkBufferUsageStorageBufferBit, nil, 0)
	}
	var z T
	return slot.uploadSlice(d, cmd, b, vkBufferUsageStorageBufferBit, unsafe.Pointer(&s[0]), uint64(len(s))*uint64(unsafe.Sizeof(z)))
}

func (s *frameSlot) ensureStageSpace(d *Device, needBytes uint64) (uint64, bool) {
	off := (s.stageOff + 15) &^ 15
	if s.stageBuf.buf == 0 || s.stageBuf.capBytes < off+needBytes {
		if s.stageBuf.buf != 0 && off > 0 {
			s.retiredStage = append(s.retiredStage, s.stageBuf)
			s.stageBuf = vkBufferMem{}
		}
		if _, ok := s.stageBuf.ensure(d, max(needBytes, defaultStagingBytes), vkBufferUsageTransferSrcBit, 0); !ok {
			return 0, false
		}
		off = 0
	}
	if s.stageBuf.ptr == nil || s.stageBuf.capBytes < off+needBytes {
		return 0, false
	}
	return off, true
}

func uploadHostSliceRanges[T any](d *Device, cmd vkCommandBuffer, slot *frameSlot, b *vkBufferMem, s []T, ranges []scene.PoolRange) (uint64, bool) {
	if len(s) == 0 || len(ranges) == 0 {
		return 0, true
	}
	var z T
	elemBytes := uint64(unsafe.Sizeof(z))
	needBytes := uint64(len(s)) * elemBytes
	if b.buf == 0 || b.capBytes < needBytes {
		return uploadHostSlice(d, cmd, slot, b, s)
	}
	var uploaded uint64
	if b.ptr != nil {
		for _, rg := range ranges {
			start := int(rg.Start)
			end := min(start+int(rg.Count), len(s))
			if start < 0 || start >= end {
				continue
			}
			byteOff := uint64(start) * elemBytes
			chunkBytes := uint64(end-start) * elemBytes
			copy(unsafe.Slice((*byte)(unsafe.Add(b.ptr, byteOff)), chunkBytes), unsafe.Slice((*byte)(unsafe.Pointer(&s[start])), chunkBytes))
			uploaded += chunkBytes
		}
		return uploaded, true
	}
	var totalBytes uint64
	for _, rg := range ranges {
		start := int(rg.Start)
		end := min(start+int(rg.Count), len(s))
		if start < 0 || start >= end {
			continue
		}
		totalBytes += (uint64(end-start)*elemBytes + 15) &^ 15
	}
	if totalBytes == 0 {
		return 0, true
	}
	baseOff, ok := slot.ensureStageSpace(d, totalBytes)
	if !ok {
		return 0, false
	}
	slot.copyRegions = slot.copyRegions[:0]
	off := baseOff
	for _, rg := range ranges {
		start := int(rg.Start)
		end := min(start+int(rg.Count), len(s))
		if start < 0 || start >= end {
			continue
		}
		byteOff := uint64(start) * elemBytes
		chunkBytes := uint64(end-start) * elemBytes
		copy(unsafe.Slice((*byte)(unsafe.Add(slot.stageBuf.ptr, off)), chunkBytes), unsafe.Slice((*byte)(unsafe.Pointer(&s[start])), chunkBytes))
		slot.copyRegions = append(slot.copyRegions, vkBufferCopy{off, byteOff, chunkBytes})
		off = (off + chunkBytes + 15) &^ 15
		uploaded += chunkBytes
	}
	slot.stageOff = off
	if len(slot.copyRegions) > 0 {
		vkCall5(d.dp.cmdCopyBuffer, cmd, uintptr(slot.stageBuf.buf), uintptr(b.buf), uintptr(len(slot.copyRegions)), uintptr(unsafe.Pointer(&slot.copyRegions[0])))
	}
	return uploaded, true
}

func patchHostSlice[T any](d *Device, cmd vkCommandBuffer, slot *frameSlot, b *vkBufferMem, s []T, indices []uint32) (uint64, bool) {
	if len(indices) == 0 || len(s) == 0 {
		return 0, true
	}
	var z T
	elemBytes := uint64(unsafe.Sizeof(z))
	if b.buf == 0 || b.capBytes < uint64(len(s))*elemBytes {
		return 0, false
	}
	if b.ptr != nil {
		dst := unsafe.Slice((*T)(b.ptr), len(s))
		var uploaded uint64
		for _, idx := range indices {
			if i := int(idx); i < len(s) {
				dst[i] = s[i]
				uploaded += elemBytes
			}
		}
		return uploaded, true
	}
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
	// Coalesce contiguous runs and reserve stageBuf space once so all runs copy in ONE vkCmdCopyBuffer.
	totalBytes := uint64(len(slot.patchScratch)) * ((elemBytes + 15) &^ 15)
	baseOff, ok := slot.ensureStageSpace(d, totalBytes)
	if !ok {
		return 0, false
	}
	slot.copyRegions = slot.copyRegions[:0]
	off := baseOff
	var uploaded uint64
	emitRun := func(runStart, runEnd uint32) {
		runBytes := uint64(runEnd-runStart) * elemBytes
		copy(unsafe.Slice((*byte)(unsafe.Add(slot.stageBuf.ptr, off)), runBytes), unsafe.Slice((*byte)(unsafe.Pointer(&s[runStart])), runBytes))
		slot.copyRegions = append(slot.copyRegions, vkBufferCopy{off, uint64(runStart) * elemBytes, runBytes})
		off = (off + runBytes + 15) &^ 15
		uploaded += runBytes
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
		emitRun(runStart, runEnd)
		runStart, runEnd = idx, idx+1
	}
	emitRun(runStart, runEnd)
	slot.stageOff = off
	if len(slot.copyRegions) > 0 {
		vkCall5(d.dp.cmdCopyBuffer, cmd, uintptr(slot.stageBuf.buf), uintptr(b.buf), uintptr(len(slot.copyRegions)), uintptr(unsafe.Pointer(&slot.copyRegions[0])))
	}
	return uploaded, true
}

func (s *frameSlot) destroy(d *Device) {
	for _, b := range s.allBufs() {
		b.destroy(d)
	}
	for i := range s.retiredStage {
		s.retiredStage[i].destroy(d)
	}
	s.retiredStage = s.retiredStage[:0]
	s.stageBuf.destroy(d)
	d.destroyHandles(d.dp.destroyCommandPool, s.cmdPool)
	s.cmdPool, s.cmd = 0, 0
}
