package proto

import (
	"bytes"
	"encoding/binary"
	"image"
	"path/filepath"
	"reflect"
	"testing"

	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
)

func buildRichTestPacket(seq uint64, tsNS int64, panX, panY float32, release bool) *FramePacket {
	m3d := scene.IdentityMat4()
	m3d[3] = 0.001 // perspective w tilt in H[2][0]
	m3d[12] = panX
	m3d[13] = panY

	return &FramePacket{
		Header: FrameHeader2{
			FrameSeq:     seq,
			SnapGen:      seq * 10,
			TimestampNS:  tsNS,
			LayoutWidth:  1280,
			LayoutHeight: 800,
			Scale:        2,
		},
		Release: release,
		Scene: scene.GPUScene{
			SnapGen:       seq * 10,
			StoreVersion:  seq * 3,
			CurveVersion:  seq * 5,
			MetricVersion: seq * 7,
			BrushVersion:  seq * 11,
			LayoutWidth:   1280,
			LayoutHeight:  800,
			Scale:         2,
			SceneFlags:    scene.SceneFlagHasImages | scene.SceneFlagHasCustom,
			FullPoolDirty: true,
			ClearColor:    [4]float32{0.1, 0.2, 0.3, 1},
			Items: []scene.Item{
				{
					Geom:    [4]float32{10, 20, 200, 100},
					Color0:  [4]float32{1, 0, 0, 1},
					Kind:    scene.PackItemKind(scene.KindRect, 0, 0),
					ClipIdx: scene.ClipNone,
					XFFlags: scene.PackXFFlags(0, scene.FlagOpaqueRect),
				},
				{
					Geom:    [4]float32{40, 50, 120, 60},
					Color0:  [4]float32{0, 1, 0, 1},
					Kind:    scene.PackItemKind(scene.KindRect, 1, 0),
					ClipIdx: 0,
					XFFlags: scene.PackXFFlags(1, scene.FlagOpaqueRect),
				},
			},
			Bounds: []scene.CullBounds{
				{LX0: 10, LY0: 20, LX1: 210, LY1: 120, XFFlags: scene.PackXFFlags(0, 0), SpanID: 0},
				{LX0: 40, LY0: 50, LX1: 160, LY1: 110, XFFlags: scene.PackXFFlags(1, 0), SpanID: 0},
			},
			Params: []scene.ParamEntry{
				{Color: [4]float32{0.2, 0.4, 0.6, 1}},
			},
			Transforms: []scene.TransformGPU{
				scene.TransformGPUFrom2D(scene.Transform2D{1, 0, 0, 1, panX, panY}, 2, true),
				scene.TransformGPUFromMat4(m3d, 2, true),
			},
			Clips: []scene.ClipNode{
				{Rect: [4]float32{0, 0, 1000, 700}, ParentIdx: scene.ClipNone, XFIdx: 0},
			},
			Glyphs:           []scene.GlyphInst{{DXQ4: 16, DYQ4: -32, MetricIdx: 0, Flags: 1}},
			GlyphMetrics:     []scene.GlyphMetric{{U0: 0.1, V0: 0.2, DU: 0.05, DV: 0.08, W: 12, H: 16, Page: 0, AtlasKind: uint32(scene.AtlasMask)}},
			CurveShapes:      []scene.CurveShapeGPU{{}},
			CurveBands:       []scene.CurveBandGPU{{}},
			CurveIndices:     []uint32{0, 1, 2}, // intentional odd count to verify 8B alignment padding
			CurveSegs:        []scene.CurveSegGPU{{}},
			Brushes:          []scene.BrushGPU{{}},
			GradStops:        []scene.GradientStopGPU{{}},
			CustomBindings:   []scene.CustomTexBinding{{Tex: [4]uint16{3, 4, 0, 0}, BackdropBlur: 8.5, Flags: scene.CustomBindBackdrop}},
			Patches:          []scene.PatchRec{{Slot: 1, SpanID: 0, Flags: uint32(scene.PatchItem)}},
			DirtyItemRanges:  []scene.PoolRange{{Start: 0, Count: 2}},
			DirtyGlyphRanges: []scene.PoolRange{{Start: 0, Count: 1}},
			DirtyParamRanges: []scene.PoolRange{{Start: 0, Count: 1}},
			Spans:            []scene.SpanDesc{{FirstItem: 0, ItemCount: 2, LayerOpIdx: 0, Bounds: geom.RectF{W: 1280, H: 800}, DepthBiasPassA: true}},
			LayerOps:         []scene.LayerOp{{Kind: scene.LayerOpPush, Blend: scene.BlendNormal, Mask: scene.MaskAlpha, Opacity: 0.9, Bounds: geom.RectF{X: 1, Y: 2, W: 300, H: 200}}},
			DirtyRects:       []geom.RectF{{X: 10, Y: 20, W: 200, H: 100}},
			CompositorLayers: []driver.CompositorLayer{
				{ID: 7, Kind: driver.CompositorVibrancy, Flags: driver.CompositorFlagClipped, ZOrder: 2, Opacity: 0.85, ClipRadius: 12, Material: 3, Handle: 0xdeadbeef, Rect: geom.RectF{W: 200, H: 100}},
			},
			OverlayLayers: []scene.OverlayLayer{
				{ID: 9, ZOrder: 5, Opacity: 1, ClipRadius: 8, Handle: 0xcafe, Rect: geom.RectF{X: 50, Y: 60, W: 80, H: 30}},
			},
			Anchors: []scene.AnchorDesc{
				{NodeID: 42, XFIdx: 1, ClipIdx: 0, LocalRect: geom.RectF{X: 40, Y: 50, W: 120, H: 60}, ZOrder: 1, Visible: true},
			},
		},
		Telemetry: FrameTelemetry{
			ItemCount:         2,
			ParamCount:        1,
			TransformCount:    2,
			ClipCount:         1,
			GlyphRunCount:     1,
			ActiveChannels:    3,
			ActiveInteractiveLeases: 1,
			BufferAgeHits:     4,
			CullMode:          uint8(scene.CullGPU),
			MemorylessDepth:   1,
			RDGMode:           uint8(gpu.RDGLowerTBDRMemoryless),
			PassCount:         2,
			TargetCount:       1,
			Draws:             2,
			Instances:         2,
			ScratchRTBytes:    4096,
			SnapshotBuildNS:   12345,
			SurfaceWidth:      1280,
			SurfaceHeight:     800,
			BufferAge:         2,
			Channels: []ChannelSample{
				{ID: 1, Kind: 2, Active: true, Value: panX},
				{ID: 2, Kind: 3, Active: false, Value: panY},
			},
		},
		DevItemToNode: []uint64{101, 202},
		Resources: FrameResources{
			Pages: []AtlasPageDelta{
				{
					Kind:      scene.AtlasColor,
					BPP:       4,
					FullReset: true,
					PageID:    0,
					W:         4,
					H:         4,
					Gen:       7,
					Rect:      image.Rect(0, 0, 2, 2),
					Stride:    8,
					Pix:       []byte{10, 20, 30, 255, 40, 50, 60, 255, 70, 80, 90, 255, 100, 110, 120, 255},
				},
			},
			Images: []ImageDelta{
				{ID: 5, Format: gpu.FormatRGBA8Premul, Width: 1, Height: 1, Stride: 4, Gen: 9, Pix: []byte{1, 2, 3, 255}},
			},
			Textures: []ExternalTextureDelta{
				{
					ID: 11, Kind: gpu.ExternalHandleSoftwareBuffer, Format: gpu.TexFormatRGBA8Premul,
					Premultiplied: true, Width: 1, Height: 1, Gen: 2, CPUStride: 4, CPUPixels: []byte{9, 8, 7, 255},
				},
			},
		},
	}
}

func TestETCHFRM2RoundtripAndReleaseOmission(t *testing.T) {
	t.Parallel()
	pkt := buildRichTestPacket(11, 55_000_000, 25, 10, false)
	wire := EncodeETCHFRM2(pkt)
	if len(wire) < frameHeaderBytes || string(wire[:8]) != FrameMagic2 {
		t.Fatalf("bad magic/header len=%d", len(wire))
	}

	got, err := DecodeETCHFRM2(wire)
	if err != nil {
		t.Fatalf("DecodeETCHFRM2: %v", err)
	}
	if got.Header.FrameSeq != pkt.Header.FrameSeq || got.Header.SnapGen != pkt.Header.SnapGen || got.Header.TimestampNS != pkt.Header.TimestampNS {
		t.Fatalf("header mismatch: %+v vs %+v", got.Header, pkt.Header)
	}
	if got.Header.Sections[SecDevItemToNode].Size == 0 || !reflect.DeepEqual(got.DevItemToNode, pkt.DevItemToNode) {
		t.Fatalf("DevItemToNode mismatch: sec=%+v got=%v", got.Header.Sections[SecDevItemToNode], got.DevItemToNode)
	}
	if !reflect.DeepEqual(got.Telemetry, pkt.Telemetry) {
		t.Fatalf("telemetry mismatch:\ngot:  %+v\nwant: %+v", got.Telemetry, pkt.Telemetry)
	}
	if len(got.Scene.Items) != 2 || len(got.Scene.CurveIndices) != 3 || len(got.Scene.CompositorLayers) != 1 || got.Scene.CompositorLayers[0].Handle != 0xdeadbeef {
		t.Fatalf("scene pools/layers mismatch: %+v", got.Scene)
	}
	if got.Scene.SceneFlags != pkt.Scene.SceneFlags || !got.Scene.FullPoolDirty ||
		got.Scene.StoreVersion != pkt.Scene.StoreVersion || got.Scene.CurveVersion != pkt.Scene.CurveVersion ||
		got.Scene.MetricVersion != pkt.Scene.MetricVersion || got.Scene.BrushVersion != pkt.Scene.BrushVersion ||
		!reflect.DeepEqual(got.Scene.DirtyItemRanges, pkt.Scene.DirtyItemRanges) ||
		!reflect.DeepEqual(got.Scene.DirtyGlyphRanges, pkt.Scene.DirtyGlyphRanges) ||
		!reflect.DeepEqual(got.Scene.DirtyParamRanges, pkt.Scene.DirtyParamRanges) {
		t.Fatalf("incremental scene metadata lost on wire: got=%+v", got.Scene)
	}
	if len(got.Resources.Pages) != 1 || !bytes.Equal(got.Resources.Pages[0].Pix, pkt.Resources.Pages[0].Pix) ||
		len(got.Resources.Images) != 1 || len(got.Resources.Textures) != 1 ||
		!bytes.Equal(got.Resources.Textures[0].CPUPixels, pkt.Resources.Textures[0].CPUPixels) {
		t.Fatalf("resources mismatch: %+v", got.Resources)
	}

	// Verify ApplyResourcesWithOffset mirrors cleanly onto PagedAtlas, ImageCache, and TextureRegistry.
	res := gpu.Resources{
		ColorAtlas: atlas.NewPaged(atlas.Options{BPP: 4, InitialSize: 4, MaxPageSize: 64, MaxPages: 4, LazyFirstPage: true}),
		Images:     gpu.NewImageCache(0),
		Textures:   gpu.NewTextureRegistry(),
	}
	defer res.Textures.Close()
	ApplyResourcesWithOffset(res, got.Resources, 1<<32)
	pg := res.ColorAtlas.Page(0)
	if pg == nil || pg.Generation() != 7+(1<<32) || pg.Pix[0] != 10 || pg.Pix[3] != 255 {
		t.Fatalf("ApplyResourcesWithOffset did not apply pixels/genOffset onto ColorAtlas page: %+v", pg)
	}
	if im, ok := res.Images.Get(5, 0); !ok || im.Generation != 9+(1<<32) || im.Pix[0] != 1 {
		t.Fatalf("ApplyResourcesWithOffset did not mirror ImageCache entry: ok=%v %+v", ok, im)
	}
	if tx, ok := res.Textures.Get(11); !ok || tx.Desc.Width != 1 || len(tx.Desc.CPUPixels) != 4 || tx.Desc.CPUPixels[0] != 9 {
		t.Fatalf("ApplyResourcesWithOffset did not mirror TextureRegistry entry: ok=%v %+v", ok, tx)
	}

	stripped := StripResourcesETCHFRM2(wire)
	if len(stripped) >= len(wire) {
		t.Fatalf("StripResourcesETCHFRM2 did not shrink wire: %d >= %d", len(stripped), len(wire))
	}
	strippedGot, err := DecodeETCHFRM2(stripped)
	if err != nil {
		t.Fatalf("DecodeETCHFRM2(stripped): %v", err)
	}
	if len(strippedGot.Resources.Pages) != 0 || len(strippedGot.Resources.Images) != 0 || len(strippedGot.Resources.Textures) != 0 ||
		strippedGot.Scene.SceneFlags != pkt.Scene.SceneFlags {
		t.Fatalf("StripResourcesETCHFRM2 corrupt decode: res=%+v flags=%v", strippedGot.Resources, strippedGot.Scene.SceneFlags)
	}

	// Release mode must omit DevItemToNode section cleanly (0 bytes in wire).
	relPkt := buildRichTestPacket(12, 60_000_000, 0, 0, true)
	relWire := EncodeETCHFRM2(relPkt)
	relGot, err := DecodeETCHFRM2(relWire)
	if err != nil {
		t.Fatalf("DecodeETCHFRM2 release: %v", err)
	}
	if !relGot.Release || relGot.Header.Sections[SecDevItemToNode] != (SectionEntry{}) || len(relGot.DevItemToNode) != 0 {
		t.Fatalf("release frame leaked DevItemToNode: release=%v sec=%+v nodes=%v", relGot.Release, relGot.Header.Sections[SecDevItemToNode], relGot.DevItemToNode)
	}
}

func TestETCHFRM2BoundsSafety(t *testing.T) {
	t.Parallel()
	pkt := buildRichTestPacket(1, 1000, 0, 0, false)
	valid := EncodeETCHFRM2(pkt)

	var dst FramePacket
	if err := DecodeETCHFRM2Into(valid[:16], &dst); err != ErrBadPayload {
		t.Fatalf("short frame err = %v, want ErrBadPayload", err)
	}
	badMagic := append([]byte(nil), valid...)
	copy(badMagic[:8], "BADMAGIC")
	if err := DecodeETCHFRM2Into(badMagic, &dst); err != ErrBadMagic2 {
		t.Fatalf("bad magic err = %v, want ErrBadMagic2", err)
	}
	badVer := append([]byte(nil), valid...)
	binary.LittleEndian.PutUint32(badVer[8:12], 99)
	if err := DecodeETCHFRM2Into(badVer, &dst); err != ErrBadVersion {
		t.Fatalf("bad version err = %v, want ErrBadVersion", err)
	}
	// Truncate mid-stream.
	if err := DecodeETCHFRM2Into(valid[:len(valid)-4], &dst); err == nil {
		t.Fatal("expected bounds error on truncated wire")
	}
	// Overflow section size in header table.
	badSec := append([]byte(nil), valid...)
	binary.LittleEndian.PutUint32(badSec[72+SecScenePools*16+4:72+SecScenePools*16+8], 0x7fffffff)
	if err := DecodeETCHFRM2Into(badSec, &dst); err != ErrBounds {
		t.Fatalf("section overflow err = %v, want ErrBounds", err)
	}
}

func TestSnapBundleScrubAndTransformGPUPick(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "session.etch-snap")
	f0 := buildRichTestPacket(1, 10_000_000, 0, 0, false)
	f1 := buildRichTestPacket(2, 26_000_000, 120, 40, false)
	f2 := buildRichTestPacket(3, 42_000_000, 200, 80, false)

	if err := WriteSnapFile(path, f0, f1, f2); err != nil {
		t.Fatalf("WriteSnapFile: %v", err)
	}
	scrubber, err := ReadSnapFile(path)
	if err != nil {
		t.Fatalf("ReadSnapFile: %v", err)
	}
	if scrubber.Len() != 3 {
		t.Fatalf("scrubber.Len() = %d, want 3", scrubber.Len())
	}

	var cur FramePacket
	idx, err := scrubber.ScrubTime(30_000_000, &cur)
	if err != nil || idx != 1 || cur.Header.FrameSeq != 2 {
		t.Fatalf("ScrubTime mismatch: idx=%d seq=%d err=%v", idx, cur.Header.FrameSeq, err)
	}

	// Project local point (60, 70) through Transform[1] (3D perspective + pan (120, 40))
	// and verify PickSceneNode resolves node 202 back to local coords!
	t1 := cur.Scene.Transforms[1]
	lx, ly := float32(60), float32(70)
	hx := t1.H[0][0]*lx + t1.H[0][1]*ly + t1.H[0][3]
	hy := t1.H[1][0]*lx + t1.H[1][1]*ly + t1.H[1][3]
	hw := t1.H[2][0]*lx + t1.H[2][1]*ly + t1.H[2][3]
	wx, wy := hx/hw, hy/hw

	hit := PickSceneNode(&cur.Scene, cur.DevItemToNode, wx, wy)
	if !hit.Hit || hit.ItemIdx != 1 || hit.NodeID != 202 || hit.Transform != 1 {
		t.Fatalf("PickSceneNode failed under TransformGPU 3D/pan: wx=%v wy=%v hit=%+v", wx, wy, hit)
	}

	idxSeq, err := scrubber.ScrubSeq(3, &cur)
	if err != nil || idxSeq != 2 || cur.Header.FrameSeq != 3 {
		t.Fatalf("ScrubSeq mismatch: idx=%d seq=%d err=%v", idxSeq, cur.Header.FrameSeq, err)
	}
	if _, err := scrubber.FrameBytes(99); err != ErrBadSnapIndex {
		t.Fatalf("out-of-range FrameBytes err = %v, want ErrBadSnapIndex", err)
	}
}

func TestFrameReadyAndAckCodecs(t *testing.T) {
	t.Parallel()
	fr := FrameReady{WinID: 2, Slot: 1, ByteLen: 1024, Flags: 3, FrameSeq: 42, SubmitNS: 9999}
	raw := AppendFrameReady(nil, fr)
	gotFR, inline, err := DecodeFrameReady(raw)
	if err != nil || gotFR != fr || len(inline) != 0 {
		t.Fatalf("DecodeFrameReady mismatch: %+v inline=%d err=%v", gotFR, len(inline), err)
	}

	inlineReady := FrameReady{WinID: 2, Slot: -1, ByteLen: 4, FrameSeq: 43}
	inBuf := append(AppendFrameReady(nil, inlineReady), 1, 2, 3, 4)
	gotIn, inData, err := DecodeFrameReady(inBuf)
	if err != nil || gotIn != inlineReady || !bytes.Equal(inData, []byte{1, 2, 3, 4}) {
		t.Fatalf("inline DecodeFrameReady mismatch: %+v data=%v err=%v", gotIn, inData, err)
	}

	ack := FrameAck{
		WinID:           2,
		CullMode:        uint8(scene.CullGPU),
		RDGMode:         uint8(gpu.RDGLowerTBDRMemoryless),
		MemorylessDepth: 1,
		Contended:       true,
		FrameSeq:        42,
		HostQueueNS:     1000,
		HostDecodeNS:    2000,
		HostRenderNS:    3000,
		HostPresentNS:   4000,
		BufferAge:       2,
		ScratchRTBytes:  8192,
	}
	gotAck, err := DecodeFrameAck(AppendFrameAck(nil, ack))
	if err != nil || gotAck != ack {
		t.Fatalf("DecodeFrameAck mismatch: %+v vs %+v err=%v", gotAck, ack, err)
	}
}

func BenchmarkDecodeETCHFRM2IntoZeroAlloc(b *testing.B) {
	pkt := buildRichTestPacket(7, 16_000_000, 15, 25, false)
	wire := EncodeETCHFRM2(pkt)
	var dst FramePacket
	if err := DecodeETCHFRM2Into(wire, &dst); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := DecodeETCHFRM2Into(wire, &dst); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSnapScrubZeroAlloc(b *testing.B) {
	f0 := buildRichTestPacket(1, 10_000_000, 0, 0, false)
	f1 := buildRichTestPacket(2, 26_000_000, 120, 40, false)
	var buf bytes.Buffer
	_ = buf
	path := filepath.Join(b.TempDir(), "bench.etch-snap")
	if err := WriteSnapFile(path, f0, f1); err != nil {
		b.Fatal(err)
	}
	scrubber, err := ReadSnapFile(path)
	if err != nil {
		b.Fatal(err)
	}
	var dst FramePacket
	if err := scrubber.Scrub(1, &dst); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := scrubber.Scrub(1, &dst); err != nil {
			b.Fatal(err)
		}
	}
}

func TestETCHFRM2I420TextureForwardsChromaV(t *testing.T) {
	t.Parallel()
	pkt := buildRichTestPacket(12, 1_000_000, 3, 1, false)
	pkt.Resources.Textures = []ExternalTextureDelta{{
		ID: 21, Kind: gpu.ExternalHandleSoftwareBuffer, Format: gpu.TexFormatI420,
		Width: 2, Height: 2, Gen: 1,
		CPUStride: 2, CPUPixels: []byte{16, 32, 48, 64},
		CPUChromaStride: 1, CPUChroma: []byte{100}, CPUChromaV: []byte{200},
	}}
	got, err := DecodeETCHFRM2(EncodeETCHFRM2(pkt))
	if err != nil {
		t.Fatalf("DecodeETCHFRM2: %v", err)
	}
	if len(got.Resources.Textures) != 1 {
		t.Fatalf("textures = %d, want 1", len(got.Resources.Textures))
	}
	tx := got.Resources.Textures[0]
	if !bytes.Equal(tx.CPUChroma, []byte{100}) || !bytes.Equal(tx.CPUChromaV, []byte{200}) || !bytes.Equal(tx.CPUPixels, []byte{16, 32, 48, 64}) {
		t.Fatalf("I420 planes lost on wire: %+v", tx)
	}

	res := gpu.Resources{Textures: gpu.NewTextureRegistry()}
	defer res.Textures.Close()
	ApplyResources(res, got.Resources)
	e, ok := res.Textures.Get(21)
	if !ok || !bytes.Equal(e.Desc.CPUChroma, []byte{100}) || !bytes.Equal(e.Desc.CPUChromaV, []byte{200}) {
		t.Fatalf("ApplyResources dropped CPUChromaV: ok=%v %+v", ok, e.Desc)
	}
}

func TestApplyResourcesRejectsRawCrossProcessGPUHandlesAndDefaultsFDMinusOne(t *testing.T) {
	t.Parallel()

	res := gpu.Resources{Textures: gpu.NewTextureRegistry()}
	defer res.Textures.Close()

	// Seed slot 7 with a valid software buffer so we can also confirm raw handle updates evict stale slots.
	ApplyResources(res, FrameResources{
		Textures: []ExternalTextureDelta{{
			ID: 7, Kind: gpu.ExternalHandleSoftwareBuffer, Format: gpu.TexFormatRGBA8Premul,
			Width: 1, Height: 1, Gen: 1, Handle: 0xdeadbeef, AuxHandle: 0xcafebabe,
			CPUStride: 4, CPUPixels: []byte{1, 2, 3, 255},
		}},
	})
	swEntry, ok := res.Textures.Get(7)
	if !ok {
		t.Fatal("expected valid SoftwareBuffer texture to be applied")
	}
	if swEntry.Desc.FD != -1 {
		t.Fatalf("SoftwareBuffer FD = %d, want -1", swEntry.Desc.FD)
	}
	if swEntry.Desc.Handle != 0 || swEntry.Desc.AuxHandle != 0 || swEntry.Desc.SyncFence != 0 || swEntry.Desc.SyncValue != 0 {
		t.Fatalf("expected raw handles/sync cleared on IPC SoftwareBuffer, got %+v", swEntry.Desc)
	}

	// Reject every raw cross-process GPU handle kind (and DMA-BUF without SCM_RIGHTS FD).
	rawKinds := []gpu.ExternalHandleKind{
		gpu.ExternalHandleIOSurface,
		gpu.ExternalHandleMTLTexture,
		gpu.ExternalHandleDMABuf,
		gpu.ExternalHandleVkImage,
		gpu.ExternalHandleDXGIShared,
	}
	var deltas []ExternalTextureDelta
	for i, kind := range rawKinds {
		deltas = append(deltas, ExternalTextureDelta{
			ID: uint16(100 + i), Kind: kind, Format: gpu.TexFormatBGRA8Premul,
			Width: 4, Height: 4, Gen: 1, Handle: 0x12345678, AuxHandle: 0x87654321,
		})
	}
	// Also attempt to replace slot 7 with a raw GPU handle and insert a truncated SoftwareBuffer on slot 200.
	deltas = append(deltas,
		ExternalTextureDelta{
			ID: 7, Kind: gpu.ExternalHandleIOSurface, Format: gpu.TexFormatBGRA8Premul,
			Width: 2, Height: 2, Gen: 2, Handle: 0xdeadbeef,
		},
		ExternalTextureDelta{
			ID: 200, Kind: gpu.ExternalHandleSoftwareBuffer, Format: gpu.TexFormatRGBA8Premul,
			Width: 4, Height: 4, Gen: 1, CPUStride: 16, CPUPixels: []byte{1, 2, 3, 4}, // truncated
		},
	)
	ApplyResources(res, FrameResources{Textures: deltas})

	for i, kind := range rawKinds {
		if e, exists := res.Textures.Get(uint16(100 + i)); exists {
			t.Fatalf("raw GPU handle kind %v unexpectedly accepted into TextureRegistry: %+v", kind, e.Desc)
		}
	}
	if _, exists := res.Textures.Get(7); exists {
		t.Fatal("raw GPU handle update on existing slot 7 should delete rather than keep/import")
	}
	if _, exists := res.Textures.Get(200); exists {
		t.Fatal("truncated SoftwareBuffer should be rejected by ApplyResources")
	}
}
