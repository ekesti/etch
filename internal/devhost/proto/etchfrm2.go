package proto

import (
	"encoding/binary"
	"errors"
	"image"
	"math"
	"unsafe"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
)

// ETCHFRM2 magic, version, and section identifiers (6 flat binary sections).
const (
	FrameMagic2   = "ETCHFRM2"
	FrameVersion2 = uint32(2)

	SectionCount     = 6
	SecHeader        = 0
	SecScenePools    = 1
	SecLayersSpans   = 2
	SecTelemetry     = 3
	SecDevItemToNode = 4
	SecResources     = 5

	frameHeaderBytes       = 72 + SectionCount*16 // 168 bytes
	poolSubheaderPadBytes  = 112                  // 18*uint32 (72B) + 4B flags + 4*uint64 versions (32B) + 4B pad
	poolExtMetaBytes       = 32                   // PoolEpoch (8B) + CurveCompactEpoch (8B) + DirtyTracked (4B) + nDirtyXF (4B) + nDirtyClip (4B) + pad (4B)
	secScenePoolsExtMeta   = uint32(1 << 0)
	layerSubheaderBytes    = 24 // 6*uint32
	telemetryFixedBytes    = 96
	channelSampleBytes     = 12
	customBindingBytes     = 20
	layerOpWireBytes       = 84
	spanDescWireBytes      = 48
	dirtyRectWireBytes     = 32
	compositorWireBytes    = 104
	overlayWireBytes       = 96
	anchorWireBytes        = 56
	resourceSubheaderBytes = 12
	atlasPageHeaderBytes   = 44
	imageChunkHeaderBytes  = 32
	extTexChunkHeaderBytes = 56

	FrameReadyBytes = 32
	FrameAckBytes   = 56
)

type FrameFlags2 uint32

const (
	FrameFlagOpaque FrameFlags2 = 1 << iota
	FrameFlagRelease
	FrameFlagHasDevNodes
	FrameFlagHasRes
	FrameFlagFullReset
)

var (
	ErrBadMagic2  = errors.New("devhost/proto: invalid ETCHFRM2 magic")
	ErrBadVersion = errors.New("devhost/proto: unsupported ETCHFRM2 version")
	ErrBounds     = errors.New("devhost/proto: section or element bounds exceeded")
	le            = binary.LittleEndian
)

type (
	SectionEntry struct {
		Offset, Size, Count, Flags uint32
	}
	FrameHeader2 struct {
		Version      uint32
		Flags        FrameFlags2
		FrameSeq     uint64
		SnapGen      uint64
		TimestampNS  int64
		LayoutWidth  float32
		LayoutHeight float32
		Scale        float32
		ClearColor   [4]float32
		Sections     [SectionCount]SectionEntry
	}
	ChannelSample struct {
		ID     uint32  `json:"id"`
		Kind   uint8   `json:"kind"`
		Active bool    `json:"active"`
		Value  float32 `json:"value"`
	}
	FrameTelemetry struct {
		ItemCount         uint32          `json:"item_count"`
		ParamCount        uint32          `json:"param_count"`
		TransformCount    uint32          `json:"transform_count"`
		ClipCount         uint32          `json:"clip_count"`
		GlyphRunCount     uint32          `json:"glyph_run_count"`
		ActiveChannels    uint32          `json:"active_channels"`
		ActiveInteractiveLeases uint32          `json:"active_interactive_leases"`
		BufferAgeHits     uint32          `json:"buffer_age_hits"`
		CullMode          uint8           `json:"cull_mode"`
		MemorylessDepth   uint8           `json:"memoryless_depth"`
		RDGMode           uint8           `json:"rdg_mode"`
		PassCount         uint32          `json:"pass_count"`
		TargetCount       uint32          `json:"target_count"`
		Draws             uint32          `json:"draws"`
		Instances         uint32          `json:"instances"`
		ScratchRTBytes    uint64          `json:"scratch_rt_bytes"`
		SnapshotBuildNS   int64           `json:"snapshot_build_ns"`
		SurfaceWidth      float32         `json:"surface_width"`
		SurfaceHeight     float32         `json:"surface_height"`
		BufferAge         uint32          `json:"buffer_age"`
		Channels          []ChannelSample `json:"channels,omitempty"`
	}
	AtlasPageDelta struct {
		Kind      scene.AtlasKind
		BPP       uint8
		FullReset bool
		PageID    atlas.PageID
		W, H      int
		Gen       uint64
		Rect      image.Rectangle
		Stride    int
		Pix       []byte
	}
	ImageDelta struct {
		ID                    uint16
		Format                gpu.ImageFormat
		Width, Height, Stride int
		Gen                   uint64
		Pix                   []byte
	}
	ExternalTextureDelta struct {
		ID              uint16
		Deleted         bool
		Kind            gpu.ExternalHandleKind
		Format          gpu.TextureFormat
		ColorSpace      gpu.YCbCrColorSpace
		Range           gpu.YCbCrRange
		Premultiplied   bool
		Width, Height   int
		Gen             uint32
		Handle          uint64
		AuxHandle       uint64
		CPUStride       int
		CPUPixels       []byte
		CPUChromaStride int
		CPUChroma       []byte // NV12: interleaved CbCr; I420: Cb (U) plane
		CPUChromaV      []byte // I420 only: Cr (V) plane
	}
	FrameResources struct {
		Pages    []AtlasPageDelta
		Images   []ImageDelta
		Textures []ExternalTextureDelta
	}
	FramePacket struct {
		Header        FrameHeader2
		Scene         scene.GPUScene
		Telemetry     FrameTelemetry
		DevItemToNode []uint64
		Resources     FrameResources
		Release       bool
	}
	FrameReady struct {
		WinID    uint32
		Slot     int32 // >=0: SHM slot index; <0: inline in MsgFrame
		ByteLen  uint32
		Flags    uint32
		FrameSeq uint64
		SubmitNS int64
	}
	FrameAck struct {
		WinID, BufferAge, ScratchRTBytes   uint32
		CullMode, RDGMode, MemorylessDepth uint8
		Contended                          bool
		FrameSeq                           uint64
		HostQueueNS, HostDecodeNS          int64
		HostRenderNS, HostPresentNS        int64
	}
	PickHit struct {
		Hit       bool    `json:"hit"`
		ItemIdx   int     `json:"item_idx"`
		NodeID    uint64  `json:"node_id"`
		Kind      uint8   `json:"kind"`
		Transform uint16  `json:"transform"`
		LocalX    float32 `json:"local_x"`
		LocalY    float32 `json:"local_y"`
	}
)

func (r *FrameResources) Reset() {
	r.Pages, r.Images, r.Textures = r.Pages[:0], r.Images[:0], r.Textures[:0]
}
func (p *FramePacket) Reset() {
	p.Header = FrameHeader2{}
	p.Scene.Reset()
	chans := p.Telemetry.Channels[:0]
	p.Telemetry = FrameTelemetry{Channels: chans}
	p.DevItemToNode = p.DevItemToNode[:0]
	p.Resources.Reset()
	p.Release = false
}

func apU16(b []byte, v uint16) []byte  { return le.AppendUint16(b, v) }
func apU32(b []byte, v uint32) []byte  { return le.AppendUint32(b, v) }
func apU64(b []byte, v uint64) []byte  { return le.AppendUint64(b, v) }
func apF32(b []byte, v float32) []byte { return le.AppendUint32(b, math.Float32bits(v)) }
func apRect(b []byte, r geom.RectF) []byte {
	return apU64(apU64(apU64(apU64(b, math.Float64bits(r.X)), math.Float64bits(r.Y)), math.Float64bits(r.W)), math.Float64bits(r.H))
}
func rdU16(b []byte, off *int) uint16  { v := le.Uint16(b[*off : *off+2]); *off += 2; return v }
func rdU32(b []byte, off *int) uint32  { v := le.Uint32(b[*off : *off+4]); *off += 4; return v }
func rdU64(b []byte, off *int) uint64  { v := le.Uint64(b[*off : *off+8]); *off += 8; return v }
func rdF32(b []byte, off *int) float32 { return math.Float32frombits(rdU32(b, off)) }
func rdF64(b []byte, off *int) float64 { return math.Float64frombits(rdU64(b, off)) }
func rdRect(b []byte, off *int) geom.RectF {
	return geom.RectF{X: rdF64(b, off), Y: rdF64(b, off), W: rdF64(b, off), H: rdF64(b, off)}
}
func orPos[T ~float32 | ~uint64](a, b T) T {
	if a != 0 {
		return a
	}
	return b
}

// AppendFrameReady encodes r onto dst (32 bytes, 0 allocs with capacity).
func AppendFrameReady(dst []byte, r FrameReady) []byte {
	return apU64(apU64(apU32(apU32(apU32(apU32(dst, r.WinID), uint32(r.Slot)), r.ByteLen), r.Flags), r.FrameSeq), uint64(r.SubmitNS))
}

func DecodeFrameReady(src []byte) (FrameReady, []byte, error) {
	if len(src) < FrameReadyBytes {
		return FrameReady{}, nil, ErrBadPayload
	}
	off := 0
	r := FrameReady{
		WinID: rdU32(src, &off), Slot: int32(rdU32(src, &off)), ByteLen: rdU32(src, &off),
		Flags: rdU32(src, &off), FrameSeq: rdU64(src, &off), SubmitNS: int64(rdU64(src, &off)),
	}
	rest := src[FrameReadyBytes:]
	if r.Slot < 0 {
		if uint64(r.ByteLen) > uint64(len(rest)) {
			return FrameReady{}, nil, ErrBadPayload
		}
		return r, rest[:r.ByteLen], nil
	}
	if len(rest) != 0 {
		return FrameReady{}, nil, ErrBadPayload
	}
	return r, nil, nil
}

func AppendFrameAck(dst []byte, a FrameAck) []byte {
	dst = apU32(dst, a.WinID)
	dst = append(dst, a.CullMode, a.RDGMode, a.MemorylessDepth, boolToByte(a.Contended))
	dst = apU64(apU64(apU64(apU64(apU64(dst, a.FrameSeq), uint64(a.HostQueueNS)), uint64(a.HostDecodeNS)), uint64(a.HostRenderNS)), uint64(a.HostPresentNS))
	return apU32(apU32(dst, a.BufferAge), a.ScratchRTBytes)
}

func DecodeFrameAck(src []byte) (FrameAck, error) {
	if len(src) != FrameAckBytes {
		return FrameAck{}, ErrBadPayload
	}
	off := 8
	return FrameAck{
		WinID: le.Uint32(src[0:4]), CullMode: src[4], RDGMode: src[5], MemorylessDepth: src[6], Contended: src[7] != 0,
		FrameSeq: rdU64(src, &off), HostQueueNS: int64(rdU64(src, &off)), HostDecodeNS: int64(rdU64(src, &off)),
		HostRenderNS: int64(rdU64(src, &off)), HostPresentNS: int64(rdU64(src, &off)),
		BufferAge: rdU32(src, &off), ScratchRTBytes: rdU32(src, &off),
	}, nil
}

// AppendETCHFRM2 serializes pkt into ETCHFRM2 format appended to dst (0 allocs with capacity).
func AppendETCHFRM2(dst []byte, pkt *FramePacket) []byte {
	if pkt == nil {
		return dst
	}
	base := len(dst)
	dst = growZero(dst, frameHeaderBytes)
	var secs [SectionCount]SectionEntry
	secs[SecHeader] = SectionEntry{Offset: 0, Size: frameHeaderBytes, Count: 1}
	flags := pkt.Header.Flags &^ (FrameFlagRelease | FrameFlagHasDevNodes | FrameFlagHasRes)
	if opaqueRectOnlyCheck(&pkt.Scene) {
		flags |= FrameFlagOpaque
	}
	if pkt.Release {
		flags |= FrameFlagRelease
	}
	addSec := func(secIdx int, cnt uint32, bodyFn func([]byte) []byte) {
		st := len(dst) - base
		dst = pad8(bodyFn(dst), base)
		secs[secIdx] = SectionEntry{Offset: uint32(st), Size: uint32(len(dst) - base - st), Count: cnt}
	}
	addSec(SecScenePools, uint32(len(pkt.Scene.Items)), func(b []byte) []byte { return appendScenePools(b, &pkt.Scene) })
	secs[SecScenePools].Flags |= secScenePoolsExtMeta
	addSec(SecLayersSpans, uint32(len(pkt.Scene.Spans)), func(b []byte) []byte { return appendLayersSpans(b, &pkt.Scene) })
	addSec(SecTelemetry, uint32(len(pkt.Telemetry.Channels)), func(b []byte) []byte { return appendTelemetry(b, &pkt.Telemetry, &pkt.Scene) })
	if !pkt.Release && len(pkt.DevItemToNode) > 0 {
		flags |= FrameFlagHasDevNodes
		addSec(SecDevItemToNode, uint32(len(pkt.DevItemToNode)), func(b []byte) []byte {
			for _, id := range pkt.DevItemToNode {
				b = apU64(b, id)
			}
			return b
		})
	}
	if len(pkt.Resources.Pages) > 0 || len(pkt.Resources.Images) > 0 || len(pkt.Resources.Textures) > 0 {
		flags |= FrameFlagHasRes
		addSec(SecResources, uint32(len(pkt.Resources.Pages)+len(pkt.Resources.Images)+len(pkt.Resources.Textures)), func(b []byte) []byte { return appendResources(b, &pkt.Resources) })
	}

	hdr := dst[base : base+frameHeaderBytes]
	copy(hdr[0:8], FrameMagic2)
	le.PutUint32(hdr[8:12], FrameVersion2)
	le.PutUint32(hdr[12:16], uint32(flags))
	le.PutUint64(hdr[16:24], pkt.Header.FrameSeq)
	le.PutUint64(hdr[24:32], orPos(pkt.Header.SnapGen, pkt.Scene.SnapGen))
	le.PutUint64(hdr[32:40], uint64(pkt.Header.TimestampNS))
	le.PutUint32(hdr[40:44], math.Float32bits(orPos(pkt.Header.LayoutWidth, pkt.Scene.LayoutWidth)))
	le.PutUint32(hdr[44:48], math.Float32bits(orPos(pkt.Header.LayoutHeight, pkt.Scene.LayoutHeight)))
	le.PutUint32(hdr[48:52], math.Float32bits(orPos(pkt.Header.Scale, pkt.Scene.Scale)))
	for i := range 4 {
		le.PutUint32(hdr[52+i*4:56+i*4], math.Float32bits(pkt.Scene.ClearColor[i]))
	}
	for i, s := range secs {
		o := 72 + i*16
		le.PutUint32(hdr[o:o+4], s.Offset)
		le.PutUint32(hdr[o+4:o+8], s.Size)
		le.PutUint32(hdr[o+8:o+12], s.Count)
		le.PutUint32(hdr[o+12:o+16], s.Flags)
	}
	return dst
}

func EncodeETCHFRM2(pkt *FramePacket) []byte { return AppendETCHFRM2(nil, pkt) }

func DecodeETCHFRM2(src []byte) (*FramePacket, error) {
	var pkt FramePacket
	if err := DecodeETCHFRM2Into(src, &pkt); err != nil {
		return nil, err
	}
	return &pkt, nil
}

// DecodeETCHFRM2Into decodes ETCHFRM2 into dst with 0 heap allocations on reused capacity.
func DecodeETCHFRM2Into(src []byte, dst *FramePacket) error {
	if dst == nil || len(src) < frameHeaderBytes {
		return ErrBadPayload
	}
	if string(src[0:8]) != FrameMagic2 {
		return ErrBadMagic2
	}
	if le.Uint32(src[8:12]) != FrameVersion2 {
		return ErrBadVersion
	}
	dst.Reset()
	off := 12
	flags := FrameFlags2(rdU32(src, &off))
	dst.Header = FrameHeader2{
		Version: FrameVersion2, Flags: flags, FrameSeq: rdU64(src, &off), SnapGen: rdU64(src, &off),
		TimestampNS: int64(rdU64(src, &off)), LayoutWidth: rdF32(src, &off), LayoutHeight: rdF32(src, &off), Scale: rdF32(src, &off),
	}
	dst.Release = (flags & FrameFlagRelease) != 0
	for i := range 4 {
		c := rdF32(src, &off)
		dst.Header.ClearColor[i], dst.Scene.ClearColor[i] = c, c
	}
	dst.Scene.SnapGen, dst.Scene.LayoutWidth, dst.Scene.LayoutHeight, dst.Scene.Scale = dst.Header.SnapGen, dst.Header.LayoutWidth, dst.Header.LayoutHeight, dst.Header.Scale

	total, endPrev := uint64(len(src)), uint64(frameHeaderBytes)
	off = 72
	for i := range SectionCount {
		se := SectionEntry{Offset: rdU32(src, &off), Size: rdU32(src, &off), Count: rdU32(src, &off), Flags: rdU32(src, &off)}
		dst.Header.Sections[i] = se
		if i == SecHeader {
			if se.Offset != 0 || se.Size != frameHeaderBytes {
				return ErrBounds
			}
			continue
		}
		if se.Size == 0 {
			if se.Offset != 0 {
				return ErrBounds
			}
			continue
		}
		secEnd := uint64(se.Offset) + uint64(se.Size)
		if uint64(se.Offset) < endPrev || secEnd > total {
			return ErrBounds
		}
		endPrev = secEnd
	}
	secSlice := func(idx int) []byte { se := dst.Header.Sections[idx]; return src[se.Offset : se.Offset+se.Size] }
	if dst.Header.Sections[SecScenePools].Size == 0 || dst.Header.Sections[SecLayersSpans].Size == 0 || dst.Header.Sections[SecTelemetry].Size == 0 {
		return ErrBounds
	}
	if err := decodeScenePools(secSlice(SecScenePools), dst.Header.Sections[SecScenePools].Flags, &dst.Scene); err != nil {
		return err
	}
	if err := decodeLayersSpans(secSlice(SecLayersSpans), &dst.Scene); err != nil {
		return err
	}
	if err := decodeTelemetry(secSlice(SecTelemetry), &dst.Telemetry); err != nil {
		return err
	}
	if s4 := dst.Header.Sections[SecDevItemToNode]; s4.Size > 0 && !dst.Release {
		sec, cnt := secSlice(SecDevItemToNode), int(s4.Count)
		if cnt < 0 || uint64(cnt)*8 > uint64(len(sec)) {
			return ErrBounds
		}
		dst.DevItemToNode = ensureLen(dst.DevItemToNode, cnt)
		for i := range cnt {
			dst.DevItemToNode[i] = le.Uint64(sec[i*8 : i*8+8])
		}
	}
	if dst.Header.Sections[SecResources].Size > 0 {
		return decodeResources(secSlice(SecResources), &dst.Resources)
	}
	return nil
}

// StripResourcesETCHFRM2 returns a compact copy of an encoded ETCHFRM2 frame with
// Section 5 (Resources) stripped so .etch-snap rings retain scene/telemetry state
// without duplicating multi-megabyte atlas/image bitmaps across 120 frames.
func StripResourcesETCHFRM2(src []byte) []byte {
	if len(src) < frameHeaderBytes || string(src[0:8]) != FrameMagic2 || le.Uint32(src[8:12]) != FrameVersion2 {
		return append([]byte(nil), src...)
	}
	secOff := 72 + SecResources*16
	resOff := le.Uint32(src[secOff : secOff+4])
	resSz := le.Uint32(src[secOff+4 : secOff+8])
	outLen := len(src)
	if resSz > 0 && resOff >= frameHeaderBytes && uint64(resOff)+uint64(resSz) == uint64(len(src)) {
		outLen = int(resOff)
	}
	cp := make([]byte, outLen)
	copy(cp, src[:outLen])
	flags := FrameFlags2(le.Uint32(cp[12:16])) &^ FrameFlagHasRes
	le.PutUint32(cp[12:16], uint32(flags))
	clear(cp[secOff : secOff+16])
	return cp
}

func opaqueRectOnlyCheck(sc *scene.GPUScene) bool {
	if len(sc.LayerOps) > 0 || len(sc.Clips) > 0 || len(sc.Items) == 0 {
		return false
	}
	for i := range sc.Items {
		k, _, _ := scene.UnpackItemKind(sc.Items[i].Kind)
		_, fl := scene.UnpackXFFlags(sc.Items[i].XFFlags)
		if k != scene.KindRect || (fl&scene.FlagOpaqueRect) == 0 {
			return false
		}
	}
	return true
}

func appendScenePools(dst []byte, sc *scene.GPUScene) []byte {
	base := len(dst)
	dst = growZero(dst, poolSubheaderPadBytes)
	counts := [18]uint32{
		uint32(len(sc.Items)), uint32(len(sc.Bounds)), uint32(len(sc.Params)), uint32(len(sc.Transforms)),
		uint32(len(sc.Clips)), uint32(len(sc.Glyphs)), uint32(len(sc.GlyphMetrics)), uint32(len(sc.CurveShapes)),
		uint32(len(sc.CurveBands)), uint32(len(sc.CurveIndices)), uint32(len(sc.CurveSegs)), uint32(len(sc.Brushes)),
		uint32(len(sc.GradStops)), uint32(len(sc.CustomBindings)), uint32(len(sc.Patches)),
		uint32(len(sc.DirtyItemRanges)), uint32(len(sc.DirtyGlyphRanges)), uint32(len(sc.DirtyParamRanges)),
	}
	for i, c := range counts {
		le.PutUint32(dst[base+i*4:base+i*4+4], c)
	}
	dst[base+72] = sc.SceneFlags
	dst[base+73] = boolToByte(sc.FullPoolDirty)
	le.PutUint64(dst[base+76:base+84], sc.StoreVersion)
	le.PutUint64(dst[base+84:base+92], sc.CurveVersion)
	le.PutUint64(dst[base+92:base+100], sc.MetricVersion)
	le.PutUint64(dst[base+100:base+108], sc.BrushVersion)

	dst = appendHostSlice(dst, sc.Items)
	dst = appendHostSlice(dst, sc.Bounds)
	dst = appendHostSlice(dst, sc.Params)
	dst = appendHostSlice(dst, sc.Transforms)
	dst = appendHostSlice(dst, sc.Clips)
	dst = appendHostSlice(dst, sc.Glyphs)
	dst = appendHostSlice(dst, sc.GlyphMetrics)
	dst = appendHostSlice(dst, sc.CurveShapes)
	dst = appendHostSlice(dst, sc.CurveBands)
	dst = pad8(appendHostSlice(dst, sc.CurveIndices), base)
	dst = appendHostSlice(dst, sc.CurveSegs)
	dst = appendHostSlice(dst, sc.Brushes)
	dst = appendHostSlice(dst, sc.GradStops)
	for _, cb := range sc.CustomBindings {
		dst = apU32(apF32(apU16(apU16(apU16(apU16(apU16(apU16(dst, cb.Tex[0]), cb.Tex[1]), cb.Tex[2]), cb.Tex[3]), cb.MatID), 0), cb.BackdropBlur), cb.Flags)
	}
	dst = appendHostSlice(dst, sc.Patches)
	dst = appendHostSlice(dst, sc.DirtyItemRanges)
	dst = appendHostSlice(dst, sc.DirtyGlyphRanges)
	dst = appendHostSlice(dst, sc.DirtyParamRanges)
	dst = pad8(dst, base)
	extOff := len(dst)
	dst = growZero(dst, poolExtMetaBytes)
	le.PutUint64(dst[extOff:extOff+8], sc.PoolEpoch)
	le.PutUint64(dst[extOff+8:extOff+16], sc.CurveCompactEpoch)
	le.PutUint32(dst[extOff+16:extOff+20], uint32(sc.DirtyTracked))
	le.PutUint32(dst[extOff+20:extOff+24], uint32(len(sc.DirtyTransformRanges)))
	le.PutUint32(dst[extOff+24:extOff+28], uint32(len(sc.DirtyClipRanges)))
	dst = appendHostSlice(dst, sc.DirtyTransformRanges)
	return appendHostSlice(dst, sc.DirtyClipRanges)
}

func decodeScenePools(sec []byte, flags uint32, sc *scene.GPUScene) error {
	if len(sec) < poolSubheaderPadBytes {
		return ErrBounds
	}
	var counts [18]int
	for i := range counts {
		c := le.Uint32(sec[i*4 : i*4+4])
		if c > maxPayloadBytes {
			return ErrBounds
		}
		counts[i] = int(c)
	}
	sc.SceneFlags = sec[72]
	sc.FullPoolDirty = sec[73] != 0
	sc.StoreVersion = le.Uint64(sec[76:84])
	sc.CurveVersion = le.Uint64(sec[84:92])
	sc.MetricVersion = le.Uint64(sec[92:100])
	sc.BrushVersion = le.Uint64(sec[100:108])

	off := poolSubheaderPadBytes
	if !decodeHostSlice(sec, &off, counts[0], &sc.Items) || !decodeHostSlice(sec, &off, counts[1], &sc.Bounds) ||
		!decodeHostSlice(sec, &off, counts[2], &sc.Params) || !decodeHostSlice(sec, &off, counts[3], &sc.Transforms) ||
		!decodeHostSlice(sec, &off, counts[4], &sc.Clips) || !decodeHostSlice(sec, &off, counts[5], &sc.Glyphs) ||
		!decodeHostSlice(sec, &off, counts[6], &sc.GlyphMetrics) || !decodeHostSlice(sec, &off, counts[7], &sc.CurveShapes) ||
		!decodeHostSlice(sec, &off, counts[8], &sc.CurveBands) || !decodeHostSlice(sec, &off, counts[9], &sc.CurveIndices) {
		return ErrBounds
	}
	if off = (off + 7) &^ 7; off > len(sec) {
		return ErrBounds
	}
	if !decodeHostSlice(sec, &off, counts[10], &sc.CurveSegs) || !decodeHostSlice(sec, &off, counts[11], &sc.Brushes) || !decodeHostSlice(sec, &off, counts[12], &sc.GradStops) {
		return ErrBounds
	}
	if uint64(off)+uint64(counts[13])*customBindingBytes > uint64(len(sec)) {
		return ErrBounds
	}
	sc.CustomBindings = ensureLen(sc.CustomBindings, counts[13])
	for i := range counts[13] {
		tex := [4]uint16{rdU16(sec, &off), rdU16(sec, &off), rdU16(sec, &off), rdU16(sec, &off)}
		matID := rdU16(sec, &off)
		_ = rdU16(sec, &off)
		sc.CustomBindings[i] = scene.CustomTexBinding{
			Tex:          tex,
			MatID:        matID,
			BackdropBlur: rdF32(sec, &off),
			Flags:        rdU32(sec, &off),
		}
	}
	if !decodeHostSlice(sec, &off, counts[14], &sc.Patches) ||
		!decodeHostSlice(sec, &off, counts[15], &sc.DirtyItemRanges) ||
		!decodeHostSlice(sec, &off, counts[16], &sc.DirtyGlyphRanges) ||
		!decodeHostSlice(sec, &off, counts[17], &sc.DirtyParamRanges) {
		return ErrBounds
	}
	if flags&secScenePoolsExtMeta != 0 {
		if off = (off + 7) &^ 7; off+poolExtMetaBytes > len(sec) {
			return ErrBounds
		}
		sc.PoolEpoch = rdU64(sec, &off)
		sc.CurveCompactEpoch = rdU64(sec, &off)
		sc.DirtyTracked = uint8(rdU32(sec, &off))
		cXF := rdU32(sec, &off)
		cClip := rdU32(sec, &off)
		_ = rdU32(sec, &off)
		if cXF > maxPayloadBytes || cClip > maxPayloadBytes {
			return ErrBounds
		}
		if !decodeHostSlice(sec, &off, int(cXF), &sc.DirtyTransformRanges) ||
			!decodeHostSlice(sec, &off, int(cClip), &sc.DirtyClipRanges) {
			return ErrBounds
		}
	} else {
		// GPUScene.Reset preserves PoolEpoch for normal scene reuse; legacy frames
		// without ext-meta must explicitly clear all extended pool sync fields.
		sc.PoolEpoch = 0
		sc.CurveCompactEpoch = 0
		sc.DirtyTracked = 0
		sc.DirtyTransformRanges = sc.DirtyTransformRanges[:0]
		sc.DirtyClipRanges = sc.DirtyClipRanges[:0]
	}
	return nil
}

func appendLayersSpans(dst []byte, sc *scene.GPUScene) []byte {
	hdr := [6]uint32{uint32(len(sc.LayerOps)), uint32(len(sc.Spans)), uint32(len(sc.DirtyRects)), uint32(len(sc.CompositorLayers)), uint32(len(sc.OverlayLayers)), uint32(len(sc.Anchors))}
	for _, c := range hdr {
		dst = apU32(dst, c)
	}
	for _, op := range sc.LayerOps {
		dst = append(dst, byte(op.Kind), byte(op.Blend), byte(op.Mask), boolToByte(op.ExportOnly))
		dst = apF32(apF32(apU32(apU32(apU16(apU16(dst, op.ExportID), op.EffectPad), op.SpanIdx), op.SpanCount), op.Opacity), op.BlurRadius)
		for i := range 4 {
			dst = apF32(dst, op.ColorFilter[i])
		}
		dst = apRect(apF32(apF32(apF32(dst, op.ProgDir[0]), op.ProgDir[1]), op.ProgStartFrac), op.Bounds)
	}
	for _, sp := range sc.Spans {
		dst = apU32(apU32(apU32(dst, sp.FirstItem), sp.ItemCount), uint32(sp.LayerOpIdx))
		dst = apRect(append(dst, boolToByte(sp.DepthBiasPassA), 0, 0, 0), sp.Bounds)
	}
	for _, r := range sc.DirtyRects {
		dst = apRect(dst, r)
	}
	for _, cl := range sc.CompositorLayers {
		dst = append(apU32(dst, cl.ID), byte(cl.Kind), 0, 0, 0)
		dst = apU16(apF32(apF32(apU32(apU32(dst, uint32(cl.Flags)), uint32(cl.ZOrder)), cl.Opacity), cl.ClipRadius), cl.Material)
		dst = apRect(apRect(apU64(append(dst, 0, 0, 0, 0, 0, 0), uint64(cl.Handle)), cl.Rect), cl.Clip)
	}
	for _, ol := range sc.OverlayLayers {
		dst = apRect(apRect(apU64(apU32(apU32(apF32(apF32(apU32(apU32(dst, ol.ID), uint32(ol.ZOrder)), ol.Opacity), ol.ClipRadius), ol.Flags), 0), uint64(ol.Handle)), ol.Rect), ol.Clip)
	}
	for _, an := range sc.Anchors {
		dst = append(apU16(apU64(dst, an.NodeID), an.XFIdx), boolToByte(an.Visible), 0)
		dst = apU32(apU32(apRect(apU32(dst, uint32(an.ClipIdx)), an.LocalRect), uint32(an.ZOrder)), 0)
	}
	return dst
}

func decodeLayersSpans(sec []byte, sc *scene.GPUScene) error {
	if len(sec) < layerSubheaderBytes {
		return ErrBounds
	}
	off := 0
	cOps, cSpans, cDirty := int(rdU32(sec, &off)), int(rdU32(sec, &off)), int(rdU32(sec, &off))
	cComp, cOver, cAnch := int(rdU32(sec, &off)), int(rdU32(sec, &off)), int(rdU32(sec, &off))
	need := uint64(layerSubheaderBytes) + uint64(cOps)*layerOpWireBytes + uint64(cSpans)*spanDescWireBytes +
		uint64(cDirty)*dirtyRectWireBytes + uint64(cComp)*compositorWireBytes + uint64(cOver)*overlayWireBytes + uint64(cAnch)*anchorWireBytes
	if need > uint64(len(sec)) {
		return ErrBounds
	}
	sc.LayerOps = ensureLen(sc.LayerOps, cOps)
	for i := range cOps {
		k, bl, m, expOnly := scene.LayerOpKind(sec[off]), scene.BlendMode(sec[off+1]), scene.MaskMode(sec[off+2]), sec[off+3] != 0
		off += 4
		sc.LayerOps[i] = scene.LayerOp{
			Kind: k, Blend: bl, Mask: m, ExportOnly: expOnly, ExportID: rdU16(sec, &off), EffectPad: rdU16(sec, &off),
			SpanIdx: rdU32(sec, &off), SpanCount: rdU32(sec, &off), Opacity: rdF32(sec, &off), BlurRadius: rdF32(sec, &off),
			ColorFilter:   [4]float32{rdF32(sec, &off), rdF32(sec, &off), rdF32(sec, &off), rdF32(sec, &off)},
			ProgDir:       [2]float32{rdF32(sec, &off), rdF32(sec, &off)},
			ProgStartFrac: rdF32(sec, &off), Bounds: rdRect(sec, &off),
		}
	}
	sc.Spans = ensureLen(sc.Spans, cSpans)
	for i := range cSpans {
		fItem, cnt, opIdx := rdU32(sec, &off), rdU32(sec, &off), int32(rdU32(sec, &off))
		dba := sec[off] != 0
		off += 4
		sc.Spans[i] = scene.SpanDesc{FirstItem: fItem, ItemCount: cnt, LayerOpIdx: opIdx, DepthBiasPassA: dba, Bounds: rdRect(sec, &off)}
	}
	sc.DirtyRects = ensureLen(sc.DirtyRects, cDirty)
	for i := range cDirty {
		sc.DirtyRects[i] = rdRect(sec, &off)
	}
	sc.CompositorLayers = ensureLen(sc.CompositorLayers, cComp)
	for i := range cComp {
		id := rdU32(sec, &off)
		k := driver.CompositorLayerKind(sec[off])
		off += 4
		fl, zo, op, cr, mat := driver.CompositorLayerFlags(rdU32(sec, &off)), int32(rdU32(sec, &off)), rdF32(sec, &off), rdF32(sec, &off), rdU16(sec, &off)
		off += 6
		sc.CompositorLayers[i] = driver.CompositorLayer{ID: id, Kind: k, Flags: fl, ZOrder: zo, Opacity: op, ClipRadius: cr, Material: mat, Handle: uintptr(rdU64(sec, &off)), Rect: rdRect(sec, &off), Clip: rdRect(sec, &off)}
	}
	sc.OverlayLayers = ensureLen(sc.OverlayLayers, cOver)
	for i := range cOver {
		id, zo, op, cr, fl := rdU32(sec, &off), int32(rdU32(sec, &off)), rdF32(sec, &off), rdF32(sec, &off), rdU32(sec, &off)
		off += 4
		sc.OverlayLayers[i] = scene.OverlayLayer{ID: id, ZOrder: zo, Opacity: op, ClipRadius: cr, Flags: fl, Handle: uintptr(rdU64(sec, &off)), Rect: rdRect(sec, &off), Clip: rdRect(sec, &off)}
	}
	sc.Anchors = ensureLen(sc.Anchors, cAnch)
	for i := range cAnch {
		nid, xfi := rdU64(sec, &off), rdU16(sec, &off)
		vis := sec[off] != 0
		off += 2
		sc.Anchors[i] = scene.AnchorDesc{NodeID: nid, XFIdx: xfi, Visible: vis, ClipIdx: int32(rdU32(sec, &off)), LocalRect: rdRect(sec, &off), ZOrder: int32(rdU32(sec, &off))}
		off += 4
	}
	return nil
}

func appendTelemetry(dst []byte, t *FrameTelemetry, sc *scene.GPUScene) []byte {
	orLen := func(v uint32, n int) uint32 {
		if v != 0 {
			return v
		}
		return uint32(n)
	}
	dst = apU32(apU32(apU32(apU32(dst, orLen(t.ItemCount, len(sc.Items))), orLen(t.ParamCount, len(sc.Params))), orLen(t.TransformCount, len(sc.Transforms))), orLen(t.ClipCount, len(sc.Clips)))
	dst = apU32(apU32(apU32(apU32(dst, t.GlyphRunCount), t.ActiveChannels), t.ActiveInteractiveLeases), t.BufferAgeHits)
	dst = append(dst, t.CullMode, t.MemorylessDepth, t.RDGMode, 0)
	dst = apU32(apU32(apU32(apU32(apU32(dst, t.PassCount), t.TargetCount), t.Draws), t.Instances), t.BufferAge)
	dst = apU64(apU64(dst, t.ScratchRTBytes), uint64(t.SnapshotBuildNS))
	dst = apU64(apU32(apU32(apF32(apF32(dst, t.SurfaceWidth), t.SurfaceHeight), uint32(len(t.Channels))), 0), 0)
	for _, ch := range t.Channels {
		dst = apF32(append(apU32(dst, ch.ID), ch.Kind, boolToByte(ch.Active), 0, 0), ch.Value)
	}
	return dst
}

func decodeTelemetry(sec []byte, t *FrameTelemetry) error {
	if len(sec) < telemetryFixedBytes {
		return ErrBounds
	}
	off := 0
	t.ItemCount, t.ParamCount, t.TransformCount, t.ClipCount = rdU32(sec, &off), rdU32(sec, &off), rdU32(sec, &off), rdU32(sec, &off)
	t.GlyphRunCount, t.ActiveChannels, t.ActiveInteractiveLeases, t.BufferAgeHits = rdU32(sec, &off), rdU32(sec, &off), rdU32(sec, &off), rdU32(sec, &off)
	t.CullMode, t.MemorylessDepth, t.RDGMode = sec[off], sec[off+1], sec[off+2]
	off += 4
	t.PassCount, t.TargetCount, t.Draws, t.Instances, t.BufferAge = rdU32(sec, &off), rdU32(sec, &off), rdU32(sec, &off), rdU32(sec, &off), rdU32(sec, &off)
	t.ScratchRTBytes, t.SnapshotBuildNS, t.SurfaceWidth, t.SurfaceHeight = rdU64(sec, &off), int64(rdU64(sec, &off)), rdF32(sec, &off), rdF32(sec, &off)
	nChans := int(rdU32(sec, &off))
	if uint64(telemetryFixedBytes)+uint64(nChans)*channelSampleBytes > uint64(len(sec)) {
		return ErrBounds
	}
	t.Channels = ensureLen(t.Channels, nChans)
	off = telemetryFixedBytes
	for i := range nChans {
		id := rdU32(sec, &off)
		k, act := sec[off], sec[off+1] != 0
		off += 4
		t.Channels[i] = ChannelSample{ID: id, Kind: k, Active: act, Value: rdF32(sec, &off)}
	}
	return nil
}

func appendResources(dst []byte, res *FrameResources) []byte {
	dst = apU32(apU32(apU32(dst, uint32(len(res.Pages))), uint32(len(res.Images))), uint32(len(res.Textures)))
	for _, pg := range res.Pages {
		dst = append(dst, byte(pg.Kind), pg.BPP, boolToByte(pg.FullReset), 0)
		dst = apU64(apU32(apU32(apU16(apU16(dst, uint16(pg.PageID)), 0), uint32(pg.W)), uint32(pg.H)), pg.Gen)
		dst = apU32(apU32(apU32(apU32(apU32(apU32(dst, uint32(int32(pg.Rect.Min.X))), uint32(int32(pg.Rect.Min.Y))), uint32(int32(pg.Rect.Max.X))), uint32(int32(pg.Rect.Max.Y))), uint32(pg.Stride)), uint32(len(pg.Pix)))
		dst = append(dst, pg.Pix...)
	}
	for _, im := range res.Images {
		dst = append(apU16(dst, im.ID), byte(im.Format), 0)
		dst = apU32(apU32(apU64(apU32(apU32(apU32(dst, uint32(im.Width)), uint32(im.Height)), uint32(im.Stride)), im.Gen), uint32(len(im.Pix))), 0)
		dst = append(dst, im.Pix...)
	}
	for _, tx := range res.Textures {
		dst = append(apU16(dst, tx.ID), boolToByte(tx.Deleted), byte(tx.Kind), byte(tx.Format), byte(tx.ColorSpace), byte(tx.Range), boolToByte(tx.Premultiplied))
		dst = apU32(apU32(apU32(dst, uint32(tx.Width)), uint32(tx.Height)), tx.Gen)
		dst = apU32(apU32(apU32(apU32(dst, uint32(tx.CPUStride)), uint32(tx.CPUChromaStride)), uint32(len(tx.CPUPixels))), uint32(len(tx.CPUChroma)))
		dst = apU32(dst, uint32(len(tx.CPUChromaV)))
		dst = apU64(apU64(dst, tx.Handle), tx.AuxHandle)
		dst = append(dst, tx.CPUPixels...)
		dst = append(dst, tx.CPUChroma...)
		dst = append(dst, tx.CPUChromaV...)
	}
	return dst
}

func decodeResources(sec []byte, res *FrameResources) error {
	if len(sec) < resourceSubheaderBytes {
		return ErrBounds
	}
	nPages, nImages, nTextures := int(le.Uint32(sec[0:4])), int(le.Uint32(sec[4:8])), int(le.Uint32(sec[8:12]))
	off := resourceSubheaderBytes
	if uint64(off)+uint64(nPages)*uint64(atlasPageHeaderBytes+4) > uint64(len(sec)) {
		return ErrBounds
	}
	res.Pages = ensureLen(res.Pages, nPages)
	for i := range nPages {
		if off+atlasPageHeaderBytes+4 > len(sec) {
			return ErrBounds
		}
		k, bpp, full := scene.AtlasKind(sec[off]), sec[off+1], sec[off+2] != 0
		off += 4
		pid := atlas.PageID(rdU16(sec, &off))
		off += 2
		w, h, gen := int(rdU32(sec, &off)), int(rdU32(sec, &off)), rdU64(sec, &off)
		rect := image.Rect(int(int32(rdU32(sec, &off))), int(int32(rdU32(sec, &off))), int(int32(rdU32(sec, &off))), int(int32(rdU32(sec, &off))))
		stride, pixLen := int(rdU32(sec, &off)), int(rdU32(sec, &off))
		if pixLen < 0 || uint64(off)+uint64(pixLen) > uint64(len(sec)) {
			return ErrBounds
		}
		res.Pages[i] = AtlasPageDelta{Kind: k, BPP: bpp, FullReset: full, PageID: pid, W: w, H: h, Gen: gen, Rect: rect, Stride: stride, Pix: sec[off : off+pixLen]}
		off += pixLen
	}
	if uint64(off)+uint64(nImages)*uint64(imageChunkHeaderBytes) > uint64(len(sec)) {
		return ErrBounds
	}
	res.Images = ensureLen(res.Images, nImages)
	for i := range nImages {
		if off+imageChunkHeaderBytes > len(sec) {
			return ErrBounds
		}
		id := rdU16(sec, &off)
		fmtKind := gpu.ImageFormat(sec[off])
		off += 2
		w, h, stride, gen, pixLen := int(rdU32(sec, &off)), int(rdU32(sec, &off)), int(rdU32(sec, &off)), rdU64(sec, &off), int(rdU32(sec, &off))
		off += 4
		if pixLen < 0 || uint64(off)+uint64(pixLen) > uint64(len(sec)) {
			return ErrBounds
		}
		res.Images[i] = ImageDelta{ID: id, Format: fmtKind, Width: w, Height: h, Stride: stride, Gen: gen, Pix: sec[off : off+pixLen]}
		off += pixLen
	}
	if uint64(off)+uint64(nTextures)*uint64(extTexChunkHeaderBytes) > uint64(len(sec)) {
		return ErrBounds
	}
	res.Textures = ensureLen(res.Textures, nTextures)
	for i := range nTextures {
		if off+extTexChunkHeaderBytes > len(sec) {
			return ErrBounds
		}
		id := rdU16(sec, &off)
		deleted := sec[off] != 0
		kind := gpu.ExternalHandleKind(sec[off+1])
		fmtKind := gpu.TextureFormat(sec[off+2])
		cs := gpu.YCbCrColorSpace(sec[off+3])
		rng := gpu.YCbCrRange(sec[off+4])
		premul := sec[off+5] != 0
		off += 6
		w, h, gen := int(int32(rdU32(sec, &off))), int(int32(rdU32(sec, &off))), rdU32(sec, &off)
		cStride, chStride := int(int32(rdU32(sec, &off))), int(int32(rdU32(sec, &off)))
		pixLen, chromaLen, chromaVLen := int(rdU32(sec, &off)), int(rdU32(sec, &off)), int(rdU32(sec, &off))
		handle, auxHandle := rdU64(sec, &off), rdU64(sec, &off)
		if pixLen < 0 || chromaLen < 0 || chromaVLen < 0 || uint64(off)+uint64(pixLen)+uint64(chromaLen)+uint64(chromaVLen) > uint64(len(sec)) {
			return ErrBounds
		}
		var pix, chroma, chromaV []byte
		if pixLen > 0 {
			pix = sec[off : off+pixLen]
			off += pixLen
		}
		if chromaLen > 0 {
			chroma = sec[off : off+chromaLen]
			off += chromaLen
		}
		if chromaVLen > 0 {
			chromaV = sec[off : off+chromaVLen]
			off += chromaVLen
		}
		res.Textures[i] = ExternalTextureDelta{
			ID: id, Deleted: deleted, Kind: kind, Format: fmtKind, ColorSpace: cs, Range: rng, Premultiplied: premul,
			Width: w, Height: h, Gen: gen, Handle: handle, AuxHandle: auxHandle,
			CPUStride: cStride, CPUPixels: pix, CPUChromaStride: chStride, CPUChroma: chroma, CPUChromaV: chromaV,
		}
	}
	return nil
}

func ApplyResources(dst gpu.Resources, rf FrameResources) {
	ApplyResourcesWithOffset(dst, rf, 0)
}

func ApplyResourcesWithOffset(dst gpu.Resources, rf FrameResources, genOffset uint64) {
	for _, pg := range rf.Pages {
		pa := dst.AtlasFor(pg.Kind)
		if pa == nil {
			continue
		}
		gen := pg.Gen + genOffset
		cur := pa.Page(pg.PageID)
		if pg.FullReset || cur == nil || cur.Generation() != gen || cur.W != pg.W || cur.H != pg.H || cur.BPP != int(pg.BPP) {
			pa.EnsurePageSnapshot(pg.PageID, pg.W, pg.H, int(pg.BPP), gen)
		}
		if len(pg.Pix) > 0 && !pg.Rect.Empty() {
			pa.ApplyRect(pg.PageID, gen, pg.Rect, pg.Pix, pg.Stride)
		}
	}
	if dst.Images != nil {
		for _, im := range rf.Images {
			if im.ID == 0 {
				continue
			}
			if im.Width <= 0 || im.Height <= 0 || len(im.Pix) == 0 {
				dst.Images.Delete(im.ID)
				continue
			}
			dst.Images.PutSnapshot(im.ID, im.Gen+genOffset, im.Width, im.Height, im.Stride, im.Format, im.Pix)
		}
	}
	if dst.Textures != nil {
		for _, tx := range rf.Textures {
			if tx.ID == 0 {
				continue
			}
			if tx.Deleted {
				dst.Textures.Delete(tx.ID)
				continue
			}
			// Reject cross-process raw GPU handles/pointers and unpassed DMA-BUF FDs;
			// only validated CPU-backed ExternalHandleSoftwareBuffer textures are safe
			// across ETCHFRM2 IPC (Process A's in-process overlay texture bypasses IPC).
			if tx.Kind != gpu.ExternalHandleSoftwareBuffer {
				dst.Textures.Delete(tx.ID)
				continue
			}
			var pixCopy, chromaCopy, chromaVCopy []byte
			if len(tx.CPUPixels) > 0 {
				pixCopy = append([]byte(nil), tx.CPUPixels...)
			}
			if len(tx.CPUChroma) > 0 {
				chromaCopy = append([]byte(nil), tx.CPUChroma...)
			}
			if len(tx.CPUChromaV) > 0 {
				chromaVCopy = append([]byte(nil), tx.CPUChromaV...)
			}
			desc := gpu.ExternalTextureDesc{
				Kind:            gpu.ExternalHandleSoftwareBuffer,
				Width:           tx.Width,
				Height:          tx.Height,
				Format:          tx.Format,
				ColorSpace:      tx.ColorSpace,
				Range:           tx.Range,
				FD:              -1,
				Handle:          0,
				AuxHandle:       0,
				SyncFence:       0,
				SyncValue:       0,
				CPUPixels:       pixCopy,
				CPUStride:       tx.CPUStride,
				CPUChroma:       chromaCopy,
				CPUChromaV:      chromaVCopy,
				CPUChromaStride: tx.CPUChromaStride,
			}
			if _, ok := gpu.CPUPlanes(&desc); !ok {
				dst.Textures.Delete(tx.ID)
				continue
			}
			dst.Textures.PutSnapshot(tx.ID, desc)
		}
	}
}

func PickSceneNode(sc *scene.GPUScene, itemToNode []uint64, wx, wy float32) PickHit {
	if sc == nil || len(sc.Items) == 0 {
		return PickHit{}
	}
	for i := len(sc.Items) - 1; i >= 0; i-- {
		it := sc.Items[i]
		xfIdx, _ := scene.UnpackXFFlags(it.XFFlags)
		lx, ly := wx, wy
		if int(xfIdx) < len(sc.Transforms) {
			t := sc.Transforms[xfIdx]
			if t.FrontFacing == 0 {
				continue
			}
			var ok bool
			if lx, ly, ok = scene.UnprojectPoint(t, wx, wy); !ok {
				continue
			}
		}
		if it.Geom[2] <= 0 || it.Geom[3] <= 0 || lx < it.Geom[0] || lx > it.Geom[0]+it.Geom[2] || ly < it.Geom[1] || ly > it.Geom[1]+it.Geom[3] {
			continue
		}
		if !pointInClipChain(sc, it.ClipIdx, wx, wy) {
			continue
		}
		var nid uint64
		if i < len(itemToNode) {
			nid = itemToNode[i]
		}
		kind, _, _ := scene.UnpackItemKind(it.Kind)
		return PickHit{Hit: true, ItemIdx: i, NodeID: nid, Kind: uint8(kind), Transform: xfIdx, LocalX: lx, LocalY: ly}
	}
	return PickHit{}
}

func pointInClipChain(sc *scene.GPUScene, clipIdx int32, wx, wy float32) bool {
	for step := 0; clipIdx >= 0 && int(clipIdx) < len(sc.Clips) && step < 128; step++ {
		c := sc.Clips[clipIdx]
		lx, ly := wx, wy
		if int(c.XFIdx) < len(sc.Transforms) {
			var ok bool
			if lx, ly, ok = scene.UnprojectPoint(sc.Transforms[c.XFIdx], wx, wy); !ok {
				return false
			}
		}
		if lx < c.Rect[0] || lx > c.Rect[0]+c.Rect[2] || ly < c.Rect[1] || ly > c.Rect[1]+c.Rect[3] {
			return false
		}
		clipIdx = c.ParentIdx
	}
	return true
}

func appendHostSlice[T any](dst []byte, s []T) []byte {
	if len(s) == 0 {
		return dst
	}
	var zero T
	return append(dst, unsafe.Slice((*byte)(unsafe.Pointer(&s[0])), len(s)*int(unsafe.Sizeof(zero)))...)
}

func decodeHostSlice[T any](src []byte, off *int, count int, dst *[]T) bool {
	if count == 0 {
		*dst = (*dst)[:0]
		return true
	}
	var zero T
	byteLen := uint64(count) * uint64(unsafe.Sizeof(zero))
	if uint64(*off)+byteLen > uint64(len(src)) {
		return false
	}
	*dst = ensureLen(*dst, count)
	copy(unsafe.Slice((*byte)(unsafe.Pointer(&(*dst)[0])), int(byteLen)), src[*off:*off+int(byteLen)])
	*off += int(byteLen)
	return true
}

func ensureLen[T any](s []T, n int) []T {
	if n == 0 {
		return s[:0]
	}
	if cap(s) < n {
		return make([]T, n)
	}
	return s[:n]
}

func growZero(dst []byte, n int) []byte {
	start := len(dst)
	if cap(dst)-start >= n {
		dst = dst[:start+n]
		clear(dst[start:])
		return dst
	}
	return append(dst, make([]byte, n)...)
}

func pad8(dst []byte, base int) []byte {
	if rem := (len(dst) - base) & 7; rem != 0 {
		for range 8 - rem {
			dst = append(dst, 0)
		}
	}
	return dst
}
