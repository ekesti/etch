package host

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/rt"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

func (b *ctlBridge) resolveUpstreamNodeBounds(nodeID uint64) (ctl.Rect, error) {
	if !b.hasUpstream() {
		return ctl.Rect{}, errors.New("screenshot: upstream tree unavailable for node crop")
	}
	resp, err := b.upstreamCommand("tree")
	if err != nil {
		return ctl.Rect{}, fmt.Errorf("screenshot: query tree: %w", err)
	}
	if !resp.OK {
		if resp.Error != "" {
			return ctl.Rect{}, fmt.Errorf("screenshot: tree error: %s", resp.Error)
		}
		return ctl.Rect{}, errors.New("screenshot: tree query failed")
	}
	return rt.ResolveNodeBoundsFromTreeJSON(resp.Data, nodeID)
}

func (b *ctlBridge) handleScreenshot(args []string, rawArgs string) (any, error) {
	if b == nil || b.h == nil {
		return nil, errors.New("screenshot: host unavailable")
	}
	return rt.ExecuteScreenshot(context.Background(), args, rawArgs, rt.ScreenshotDeps{
		ResolveNodeBounds: b.resolveUpstreamNodeBounds,
		CapturePixels: func(_ context.Context, reqBackend string, scaleOverride float32) (rt.ScreenshotCapture, error) {
			return b.h.captureScreenshotPixels(reqBackend, scaleOverride)
		},
	})
}

func (h *Host) captureScreenshotPixels(reqBackend string, scaleOverride float32) (rt.ScreenshotCapture, error) {
	type mainSnap struct {
		direct rt.ScreenshotCapture
		hasPix bool
		hasPkt bool
		pkt    proto.FramePacket
		res    gpu.Resources
	}
	want := strings.ToLower(strings.TrimSpace(reqBackend))
	snap, ok := runOnMainResult(h, func() mainSnap {
		var out mainSnap
		backend := "software"
		if h.renderer != nil {
			if got := rt.GPUBackendName(h.renderer.Caps().Backend); got != "unknown" {
				backend = got
			}
		}
		sc := posScale(h.lastScale)
		canDirect := (scaleOverride <= 0 || math.Abs(float64(scaleOverride-sc)) <= 1e-4) &&
			(want == "" || want == "auto" || ((want == "software" || want == "sw") && backend == "software") || want == backend)
		if canDirect && len(h.lastPix) > 0 && h.lastW > 0 && h.lastH > 0 && len(h.lastPix) >= (h.lastH-1)*max(h.lastStride, h.lastW*4)+h.lastW*4 {
			out.hasPix = true
			out.direct = rt.ScreenshotCapture{
				RGBA:    append([]byte(nil), h.lastPix...),
				Stride:  max(h.lastStride, h.lastW*4),
				FullW:   h.lastW,
				FullH:   h.lastH,
				Scale:   sc,
				Backend: backend,
				Seq:     h.curPkt.Header.FrameSeq,
			}
			return out
		}
		if h.hasPkt {
			out.hasPkt = true
			deepCopyFramePacket(&out.pkt, &h.curPkt)
			out.res = h.cloneResourcesOnMain()
		}
		return out
	})
	if !ok {
		return rt.ScreenshotCapture{}, errors.New("screenshot: main thread timed out")
	}
	if snap.hasPix {
		return snap.direct, nil
	}
	if snap.res.Textures != nil {
		defer snap.res.Textures.Close()
	}
	if !snap.hasPkt {
		return rt.ScreenshotCapture{}, errors.New("screenshot: no frame rendered yet")
	}

	rgba, stride, fullW, fullH, scale, backend, err := rt.RenderSceneOffscreen(reqBackend, &snap.pkt.Scene, snap.res, scaleOverride)
	if err != nil {
		return rt.ScreenshotCapture{}, err
	}
	return rt.ScreenshotCapture{
		RGBA:    rgba,
		Stride:  stride,
		FullW:   fullW,
		FullH:   fullH,
		Scale:   scale,
		Backend: backend,
		Seq:     snap.pkt.Header.FrameSeq,
	}, nil
}

func posScale(s float32) float32 {
	if s <= 0 {
		return 1
	}
	return s
}
