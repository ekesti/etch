package host

import (
	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

// xrayStore wraps the shared rt.XrayStore for Process A FramePackets so --live
// and non-live frame capture share one canonical implementation.
type xrayStore struct {
	store *rt.XrayStore
}

func newXrayStore() *xrayStore { return &xrayStore{store: rt.NewXrayStore()} }

func (x *xrayStore) raw() *rt.XrayStore {
	if x == nil {
		return nil
	}
	return x.store
}

func (x *xrayStore) armCapture() {
	if x != nil {
		x.store.ArmCapture()
	}
}

func (x *xrayStore) userCleared() bool {
	return x != nil && x.store.UserCleared()
}

func (x *xrayStore) maybeCaptureOnMain(pkt *proto.FramePacket, plan *gpu.RDGPlan, tsNS int64) bool {
	if x == nil || pkt == nil {
		return false
	}
	return x.store.MaybeCapture(pkt.Header.FrameSeq, pkt.Header.TimestampNS, scene.CullMode(pkt.Telemetry.CullMode), &pkt.Scene, pkt.DevItemToNode, plan, tsNS)
}

func (x *xrayStore) capture(pkt *proto.FramePacket, plan *gpu.RDGPlan, tsNS int64) ctl.FrameCaptureSummary {
	if x == nil || pkt == nil {
		return ctl.FrameCaptureSummary{}
	}
	return x.store.Capture(pkt.Header.FrameSeq, pkt.Header.TimestampNS, scene.CullMode(pkt.Telemetry.CullMode), &pkt.Scene, pkt.DevItemToNode, plan, tsNS)
}

func (x *xrayStore) last() (ctl.FrameCaptureSummary, bool) {
	if x == nil {
		return ctl.FrameCaptureSummary{}, false
	}
	return x.store.Last()
}

func (x *xrayStore) list() []ctl.FrameCaptureSummary {
	if x == nil {
		return nil
	}
	return x.store.List()
}

func (x *xrayStore) clear() {
	if x != nil {
		x.store.Clear()
	}
}

func (x *xrayStore) resetForReload() {
	if x != nil {
		x.store.ResetForReload()
	}
}

func (x *xrayStore) dumpByID(id uint64) (ctl.FrameCaptureDump, bool) {
	if x == nil {
		return ctl.FrameCaptureDump{}, false
	}
	return x.store.DumpByID(id)
}

func (x *xrayStore) packetByID(id uint64, dst *proto.FramePacket) (uint64, bool) {
	if x == nil || dst == nil {
		return 0, false
	}
	var f rt.XrayFrame
	actualID, ok := x.store.FrameByID(id, &f)
	if !ok {
		return 0, false
	}
	xrayFrameToPacket(dst, &f)
	return actualID, true
}

func (x *xrayStore) latestPacket(dst *proto.FramePacket) bool {
	if x == nil || dst == nil {
		return false
	}
	var f rt.XrayFrame
	if !x.store.LatestFrame(&f) {
		return false
	}
	xrayFrameToPacket(dst, &f)
	return true
}

func xrayFrameToPacket(dst *proto.FramePacket, src *rt.XrayFrame) {
	dst.Reset()
	dst.Header.FrameSeq = src.FrameSeq
	dst.Header.TimestampNS = src.ClientTimestampNS
	dst.Telemetry.CullMode = uint8(src.CullMode)
	rt.DeepCopyScene(&dst.Scene, &src.Scene)
	dst.DevItemToNode = append(dst.DevItemToNode[:0], src.DevItemToNode...)
}

func copyRDGPlan(dst, src *gpu.RDGPlan) { rt.CopyRDGPlan(dst, src) }

func deepCopyScene(dst, src *scene.GPUScene) { rt.DeepCopyScene(dst, src) }

func deepCopyFramePacket(dst, src *proto.FramePacket) {
	if dst == nil {
		return
	}
	if src == nil {
		dst.Reset()
		return
	}
	dst.Header = src.Header
	rt.DeepCopyScene(&dst.Scene, &src.Scene)
	dst.Telemetry = src.Telemetry
	dst.Telemetry.Channels = append([]proto.ChannelSample(nil), src.Telemetry.Channels...)
	dst.DevItemToNode = append(dst.DevItemToNode[:0], src.DevItemToNode...)
	dst.Release = src.Release
	dst.Resources.Reset()
}

func buildCaptureSummary(id uint64, tsNS int64, pkt *proto.FramePacket, plan *gpu.RDGPlan) ctl.FrameCaptureSummary {
	if pkt == nil {
		return rt.BuildCaptureSummary(id, tsNS, 0, 0, nil, plan)
	}
	return rt.BuildCaptureSummary(id, tsNS, pkt.Header.FrameSeq, pkt.Header.TimestampNS, &pkt.Scene, plan)
}

func buildCaptureDump(sum ctl.FrameCaptureSummary, pkt *proto.FramePacket, plan *gpu.RDGPlan) ctl.FrameCaptureDump {
	if pkt == nil {
		return rt.BuildCaptureDump(sum, nil, nil, plan)
	}
	return rt.BuildCaptureDump(sum, &pkt.Scene, pkt.DevItemToNode, plan)
}

func itemKindName(k scene.ItemKind) string {
	switch k {
	case scene.KindRect:
		return "rect"
	case scene.KindGradient:
		return "gradient"
	case scene.KindShadow:
		return "shadow"
	case scene.KindGlyph:
		return "glyph"
	case scene.KindBezier:
		return "bezier"
	case scene.KindGlyphRun:
		return "glyph_run"
	case scene.KindCurve:
		return "curve"
	case scene.KindImage:
		return "image"
	case scene.KindCustom:
		return "custom"
	case scene.KindBackdrop:
		return "backdrop"
	default:
		return "unknown"
	}
}
