//go:build darwin

package metal

import (
	"runtime"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
)

const (
	maxInFlight, maxTrackedAtlasPages, maxBoundTextures        = 3, atlas.MaxPages, 48
	texTableShapeOff, texTableColorOff, texTableBoundOff       = maxTrackedAtlasPages, 2 * maxTrackedAtlasPages, 3 * maxTrackedAtlasPages
	texTableTotalSlots, defaultStagingBytes, maxIdleStagingBytes = texTableBoundOff + maxBoundTextures, 64 << 10, 256 << 10
)

type (
	umaBuffer struct {
		buf                     id
		ptr                     unsafe.Pointer
		capBytes                uint64
		volatile, writeCombined bool
	}
	frameUniformsGPU struct {
		ItemCount, SpanCount                                 uint32
		VPW, VPH, Scale                                      float32
		DirtyRectCount, Pad0, ChunkCount                     uint32
		OriginX, OriginY, TargetW, TargetH, DstOffX, DstOffY float32
		BackdropCount, SceneFlags                            uint32
	}
	spanDescGPU struct {
		FirstItem, ItemCount, ChunkStart, ChunkCount uint32
		CullRect                                     [4]float32
	}
	spanChunkGPU struct{ FirstItem, ItemCount, SpanIdx, CullDomain uint32 }
	texMetaGPU   struct {
		TexIdx, UVTexIdx, Flags, Pad uint32
		ROIRect                      [4]float32
	}
	groupOpUniformsGPU struct {
		Rect, AtlasRect, MaskRect, ColorFilter [4]float32
		VPW, VPH, Alpha                        float32
		BlendMode, MaskMode                    uint32
		DstSlot, SrcSlot, MaskSlot             uint32
		ScratchW, ScratchH, EffectPad, Pad0    float32
	}
	clearUniformsGPU struct {
		RectDIP, Color       [4]float32
		VPW, VPH, Pad0, Pad1 float32
	}
	blurParamsGPU struct {
		ROIOriginPx, SrcSizePx, DstSizePx [2]int32
		RadiusPx, ProgStartFrac           float32
		CopyROI                           [4]float32
		LayerBounds                       [4]float32
		ProgDir                           [2]float32
		SigmaScale                        float32
		Pad0                              uint32
	}
	frameSlot struct {
		cmd, fence, computeFence, blitFence                                                                              id
		upload                                                                                                           gpu.SceneSlotState
		items, bounds, xforms, clips, params, glyphInsts, glyphMetrics, curveShapes, curveSegs, curveBands, curveIndices umaBuffer
		brushes, gradStops, dirtyRects, spans, chunks, texSlotMap, texMetas, cullCounts, cullOffsets, visAllIds          umaBuffer
		visOpqIds, indArgs, texTable                                                                                     umaBuffer
		texSlotClear                                                                                                     []uint16
	}
)

func (b *umaBuffer) ensure(mtlDev id, rs *residencySet, needBytes uint64) bool {
	return b.ensureMode(mtlDev, rs, needBytes, false)
}
func (b *umaBuffer) ensureExact(mtlDev id, rs *residencySet, needBytes uint64) bool {
	return b.ensureMode(mtlDev, rs, needBytes, true)
}
func (b *umaBuffer) ensureMode(mtlDev id, rs *residencySet, needBytes uint64, exact bool) bool {
	if needBytes = max(needBytes, 64); b.buf != 0 && !b.volatile && b.capBytes >= needBytes {
		return false
	}
	runtime.LockOSThread()
	pool := poolPush()
	defer func() { poolPop(pool); runtime.UnlockOSThread() }()
	realloc := false
	if b.buf != 0 && b.volatile {
		b.volatile = false
		if uint64(msg1(b.buf, selSetPurgeableState, uintptr(mtlPurgeableStateNonVolatile))) == mtlPurgeableStateEmpty {
			rs.releaseTex(b.buf)
			b.buf, b.ptr, b.capBytes, realloc = 0, nil, 0, true
		} else {
			rs.add(b.buf)
		}
	}
	if b.buf != 0 && b.capBytes >= needBytes {
		return realloc
	}
	newCap := needBytes
	if !exact {
		initCap := max(needBytes+max(needBytes/8, 4096), 4096)
		newCap = max(b.capBytes*2, initCap)
	}
	opts := mtlResourceStorageModeShared
	if b.writeCombined {
		opts = mtlResourceSharedWriteCombined
	}
	newBuf := msg2(mtlDev, selNewBufferWithLengthOptions, uintptr(newCap), uintptr(opts))
	if newBuf == 0 {
		return false
	}
	rs.releaseTex(b.buf)
	b.buf, b.ptr, b.capBytes, b.volatile = newBuf, msgPtr0(newBuf, selContents), newCap, false
	rs.add(newBuf)
	return true
}
func (b *umaBuffer) destroy(rs *residencySet) {
	rs.releaseTex(b.buf)
	b.buf, b.ptr, b.capBytes, b.volatile = 0, nil, 0, false
}
func uploadSlice[T any](mtlDev id, rs *residencySet, b *umaBuffer, s []T) uint64 {
	if len(s) == 0 {
		return 0
	}
	var z T
	bytes := uint64(len(s)) * uint64(unsafe.Sizeof(z))
	if b.ensure(mtlDev, rs, bytes); b.ptr != nil {
		copy(unsafe.Slice((*byte)(b.ptr), bytes), unsafe.Slice((*byte)(unsafe.Pointer(&s[0])), bytes))
	}
	return bytes
}
func uploadRange[T any](b *umaBuffer, s []T, r scene.PoolRange) uint64 {
	start, end := int(r.Start), min(int(r.Start)+int(r.Count), len(s))
	if r.Count == 0 || b.ptr == nil || end <= start {
		return 0
	}
	var z T
	elemSz := uint64(unsafe.Sizeof(z))
	if uint64(end)*elemSz > b.capBytes {
		return 0
	}
	copy(unsafe.Slice((*T)(b.ptr), end)[start:end], s[start:end])
	return uint64(end-start) * elemSz
}
func (s *frameSlot) allBufs() [24]*umaBuffer {
	return [24]*umaBuffer{&s.items, &s.bounds, &s.xforms, &s.clips, &s.params, &s.glyphInsts, &s.glyphMetrics, &s.curveShapes, &s.curveSegs, &s.curveBands, &s.curveIndices, &s.brushes, &s.gradStops, &s.dirtyRects, &s.spans, &s.chunks, &s.texSlotMap, &s.texMetas, &s.texTable, &s.cullCounts, &s.cullOffsets, &s.visAllIds, &s.visOpqIds, &s.indArgs}
}
func (s *frameSlot) initWriteCombined() {
	for i, b := range s.allBufs() {
		b.writeCombined = i < 19
	}
}
func (s *frameSlot) ensureTexSlotMap(mtlDev id, rs *residencySet) {
	if s.texSlotMap.buf == 0 || s.texSlotMap.volatile || s.texSlotMap.capBytes < 65536*2 {
		realloc := s.texSlotMap.ensureExact(mtlDev, rs, 65536*2)
		if s.texSlotMap.ptr != nil && s.texSlotMap.capBytes >= 65536*2 {
			if realloc || len(s.texSlotClear) == 0 {
				clear(unsafe.Slice((*byte)(s.texSlotMap.ptr), 65536*2))
				s.texSlotClear = s.texSlotClear[:0]
			} else {
				// Buffer survived volatile -> non-volatile without reallocation; clear
				// stale slot entries from prior frames so images cannot vanish or alias (METAL-MISSED-01).
				sm := unsafe.Slice((*uint16)(s.texSlotMap.ptr), 65536)
				for _, k := range s.texSlotClear {
					sm[k] = 0
				}
				s.texSlotClear = s.texSlotClear[:0]
			}
		}
	}
}
func (s *frameSlot) ensureAllStatic(mtlDev id, rs *residencySet) {
	if s.texMetas.buf == 0 || s.texMetas.volatile || s.texMetas.capBytes < 64*32 {
		s.texMetas.ensureExact(mtlDev, rs, 64*32)
	}
	if s.texTable.buf == 0 || s.texTable.volatile || s.texTable.capBytes < texTableTotalSlots*8 {
		s.texTable.ensureExact(mtlDev, rs, texTableTotalSlots*8)
	}
}
func liveBuf(b *umaBuffer, fallback id) id {
	if b != nil && b.buf != 0 && !b.volatile {
		return b.buf
	}
	return fallback
}
func (s *frameSlot) destroy(rs *residencySet) {
	releaseObj(s.fence)
	releaseObj(s.computeFence)
	releaseObj(s.blitFence)
	s.fence, s.computeFence, s.blitFence = 0, 0, 0
	for _, b := range s.allBufs() {
		b.destroy(rs)
	}
}
