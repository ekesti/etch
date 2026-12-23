package d3d12

import "structs"

const (
	maxInFlight          = 3
	maxTrackedAtlasPages = 16
	atlasTexTableSlots   = 3 * maxTrackedAtlasPages
	maxBoundTextures     = 48
	maxTexTableSlots     = atlasTexTableSlots + maxBoundTextures
	maxTrackedSwapBufs   = 4
	defaultStagingBytes  = 64 << 10
	maxIdleStagingBytes  = 256 << 10
	cbvAlignBytes        = 256
	shaderVisDescHeapCap = 16384
	cpuSRVDescHeapCap    = 2048
	rtvDescHeapCap       = 128
)

// Frame-slot contiguous descriptor offsets inside the shader-visible CBV_SRV_UAV heap.
// Each slot lays out:
//   - [0..23]  : 24 frame buffer SRVs (t0..t21 structured + t22..t23 raw ByteAddressBuffer, space0)
//   - [24..28] :  5 frame buffer UAVs (u0..u4,  space0)
//   - [29..124]: 96 unified texture SRVs (t0..t95, space2)
const (
	heapOffItemsSRV = iota
	heapOffBoundsSRV
	heapOffXformsSRV
	heapOffClipsSRV
	heapOffParamsSRV
	heapOffGlyphInstsSRV
	heapOffGlyphMetricsSRV
	heapOffCurveShapesSRV
	heapOffCurveSegsSRV
	heapOffCurveBandsSRV
	heapOffCurveIndicesSRV
	heapOffBrushesSRV
	heapOffGradStopsSRV
	heapOffTexSlotMapSRV
	heapOffTexMetasSRV
	heapOffVisAllSRV
	heapOffVisOpqSRV
	heapOffDirtyRectsSRV
	heapOffSpansSRV
	heapOffChunksSRV
	heapOffCullCountsSRV
	heapOffCullOffsetsSRV
	heapOffXformsRawSRV
	heapOffClipsRawSRV
	heapFrameSRVCount
)

const (
	heapOffCullCountsUAV = heapFrameSRVCount + iota
	heapOffCullOffsetsUAV
	heapOffVisAllUAV
	heapOffVisOpqUAV
	heapOffIndArgsUAV
	heapOffTexTableStart

	heapFrameUAVCount   = heapOffTexTableStart - heapOffCullCountsUAV
	heapOffCountPerSlot = heapOffTexTableStart + maxTexTableSlots
	slotStaticEnd       = maxInFlight * heapOffCountPerSlot
)

type frameUniformsGPU struct {
	_                                                    structs.HostLayout
	ItemCount, SpanCount                                 uint32
	VPW, VPH, Scale                                      float32
	DirtyRectCount, Reserved0, ChunkCount                uint32
	OriginX, OriginY, TargetW, TargetH, DstOffX, DstOffY float32
	BackdropCount, SceneFlags                            uint32
}

type spanDescGPU struct {
	_                                       structs.HostLayout
	FirstItem, ItemCount, ChunkStart, Count uint32
	CullRect                                [4]float32
}

type spanChunkGPU struct {
	_                                         structs.HostLayout
	FirstItem, ItemCount, SpanIdx, CullDomain uint32
}

type texMetaGPU struct {
	_                                structs.HostLayout
	TexIdx, UVTexIdx, Flags, VTexIdx uint32
	ROIRect                          [4]float32
}

type groupOpUniformsGPU struct {
	_                                   structs.HostLayout
	Rect, AtlasRect, MaskRect           [4]float32
	ColorFilter                         [4]float32
	VPW, VPH, Alpha                     float32
	BlendMode, MaskMode                 uint32
	DstSlot, SrcSlot, MaskSlot          uint32
	ScratchW, ScratchH, EffectPad, Pad0 float32
}

type clearUniformsGPU struct {
	_                    structs.HostLayout
	RectDIP, Color       [4]float32
	VPW, VPH, Pad0, Pad1 float32
}

type blurParamsGPU struct {
	_                                 structs.HostLayout
	ROIOriginPx, SrcSizePx, DstSizePx [2]int32
	RadiusPx, ProgStartFrac           float32
	CopyROI                           [4]float32
	LayerBounds                       [4]float32
	ProgDir                           [2]float32
	SigmaScaleXY                      [2]float32
}

// indirectCmdArgsGPU matches the ExecuteIndirect command signature:
// 1x 32-bit root constant (baseInstance) + D3D12_DRAW_ARGUMENTS (4x uint32).
type indirectCmdArgsGPU struct {
	_                     structs.HostLayout
	BaseInstance          uint32
	VertexCountPerInst    uint32
	InstanceCount         uint32
	StartVertexLocation   uint32
	StartInstanceLocation uint32
}

func bool2Int(b bool) int {
	if b {
		return 1
	}
	return 0
}
