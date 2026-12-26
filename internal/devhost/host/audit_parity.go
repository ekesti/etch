package host

import (
	"strings"

	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

// CheckSceneIntegrity validates transforms, items, clips, glyphs, spans, and layer ops
// in a materialized GPUScene + RDGPlan.
func CheckSceneIntegrity(sc *scene.GPUScene, plan *gpu.RDGPlan) []string {
	return rt.CheckSceneIntegrity(sc, plan)
}

func (b *ctlBridge) handleAuditParity(_ []string, _ string) (any, error) {
	if b == nil || b.h == nil {
		return ctl.AuditParityResult{OK: false, Note: "host unavailable"}, nil
	}
	type paritySnap struct {
		hasPkt           bool
		pkt              proto.FramePacket
		liveIssues       []string
		res              gpu.Resources
		gpuPref          string
		resolvedBackend  string
		ovw, defs, rerrs uint64
	}
	snap, ran := runOnMainResult(b.h, func() paritySnap {
		var out paritySnap
		if b.h.hasPkt {
			out.hasPkt = true
			deepCopyFramePacket(&out.pkt, &b.h.curPkt)
			liveSc := &b.h.curPkt.Scene
			if b.h.lastRenderedComposite && len(b.h.compositeScene.Spans) > 0 {
				liveSc = &b.h.compositeScene
			}
			out.liveIssues = rt.CheckSceneIntegrity(liveSc, &b.h.rdgPlan)
		}
		out.res = b.h.cloneResourcesOnMain()
		out.gpuPref = strings.ToLower(strings.TrimSpace(b.h.cfg.GPUPref))
		out.resolvedBackend = b.h.resolvedBackendNameOnMain()
		out.ovw = b.h.unrenderedOverwrites.Load()
		out.defs = b.h.drawableDeferrals.Load()
		out.rerrs = b.h.renderErrors.Load()
		return out
	})
	if !ran {
		return ctl.AuditParityResult{OK: false, Note: "audit parity: main thread timed out"}, nil
	}
	if snap.res.Textures != nil {
		defer snap.res.Textures.Close()
	}

	var sc *scene.GPUScene
	if snap.hasPkt {
		sc = &snap.pkt.Scene
	}
	return rt.RunSceneParityAudit(sc, snap.res, snap.liveIssues, snap.resolvedBackend, snap.gpuPref, rt.ParityCounters{
		UnrenderedOverwrites: snap.ovw,
		DrawableDeferrals:    snap.defs,
		RenderErrors:         snap.rerrs,
	}), nil
}
