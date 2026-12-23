package host

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/devhost/devtools"
	"ekesti.dev/etch/internal/devhost/proto"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

type vaultListEntry struct {
	Key   string `json:"key"`
	Bytes int    `json:"bytes"`
}

type vaultStatusResult struct {
	KeyCount   int              `json:"key_count"`
	TotalBytes int              `json:"total_bytes"`
	Keys       []string         `json:"keys"`
	Entries    []vaultListEntry `json:"entries,omitempty"`
	Cleared    bool             `json:"cleared,omitzero"`
}

// ctlBridge exposes Process A's DevTools control server, handles host-owned L0/L1
// diagnostics (pixel, xray, capture, screenshot, vault, parity, mount), and
// lazily proxies Process B UI/L2 commands upstream.
type ctlBridge struct {
	h                *Host
	srv              *ctl.Server
	supportsAttached bool

	upMu   sync.Mutex
	upAddr string
	upCli  *ctl.Client

	mountMu  sync.RWMutex
	mount    ctl.MountConfig
	onMount  func(ctl.MountConfig) (ctl.MountConfig, error)
	getMount func() ctl.MountConfig

	pumpMu      sync.Mutex
	pumpClosed  bool
	pumpStarted bool
	pumpWake    chan struct{}
	pumpDone    chan struct{}

	pumpCliMu   sync.Mutex
	pumpCurStop chan struct{}
	pumpCurCli  *ctl.Client

	rulesWanted atomic.Bool
	rulesMask   atomic.Uint32

	closed atomic.Bool
}

func newCtlBridge(h *Host, ctlAddr, upstreamAddr string, rec *probe.Recorder) (*ctlBridge, error) {
	supportsAttached := h != nil && driver.SupportsAttachedPanel(h.cfg.Backend)
	defaultMount := ctl.MountConfig{Mode: ctl.MountInWindow}
	if supportsAttached {
		defaultMount = ctl.MountConfig{
			Mode:   ctl.MountAttachedPanel,
			Edge:   "right",
			Width:  360,
			Height: 640,
		}
	}

	b := &ctlBridge{
		h:                h,
		supportsAttached: supportsAttached,
		upAddr:           strings.TrimSpace(upstreamAddr),
		mount:            defaultMount,
	}

	var hooks ctl.Hooks
	if h != nil {
		hooks = h.ctlHooks()
	}
	srv, err := ctl.ListenWithOptions(ctlAddr, rec, ctl.ServerOptions{
		Hooks:             hooks,
		Capabilities:      b.capabilities,
		OnRulesChanged:    b.onRulesChanged,
		OnExternalCommand: b.onExternalCommand,
		Commands: map[string]ctl.RawCommandHandler{
			ctl.CmdPixel:      b.handlePixel,
			ctl.CmdXray:       b.handleXray,
			ctl.CmdCapture:    b.handleCapture,
			ctl.CmdJank:       b.handleJank,
			"frames":          b.handleFrames,
			ctl.CmdVault:      b.handleVault,
			ctl.CmdMount:      b.handleMount,
			ctl.CmdL1:         b.handleL1,
			ctl.CmdAudit:      b.handleAudit,
			ctl.CmdScreenshot: b.handleScreenshot,
			ctl.CmdInput:      b.handleInput,
			"highlight":       b.handleHighlight,
		},
		Fallback: b.fallback,
	})
	if err != nil {
		return nil, err
	}
	b.srv = srv
	return b, nil
}

func (b *ctlBridge) Addr() string {
	if b == nil || b.srv == nil {
		return ""
	}
	return b.srv.Addr()
}

func (b *ctlBridge) Server() *ctl.Server {
	if b == nil {
		return nil
	}
	return b.srv
}

func (b *ctlBridge) SetUpstream(addr string) {
	if b == nil {
		return
	}
	addr = strings.TrimSpace(addr)
	changed := false
	b.upMu.Lock()
	if b.upAddr != addr {
		if b.upCli != nil {
			_ = b.upCli.Close()
			b.upCli = nil
		}
		b.upAddr = addr
		changed = true
		if b.h != nil {
			b.h.lastSeenJankTotal.Store(0)
			b.h.lastSeenJankSeq.Store(0)
		}
	}
	b.upMu.Unlock()
	if changed && b.h != nil && b.h.mount != nil && addr != "" {
		if b.h.mount.IsOpen() {
			b.h.mount.syncUpstreamProbeAsync(true)
		}
		b.h.mount.syncOverlayUpstreamAsync()
		b.h.mount.ScheduleRefresh(devtools.RefreshMaskAll)
	}
	if changed {
		b.requestRulePumpUpdate()
	}
}

func (b *ctlBridge) Close() error {
	if b == nil || b.closed.Swap(true) {
		return nil
	}
	b.stopRulePump()
	var err error
	if b.srv != nil {
		err = b.srv.Close()
	}
	b.upMu.Lock()
	if b.upCli != nil {
		_ = b.upCli.Close()
		b.upCli = nil
	}
	b.upMu.Unlock()
	return err
}

func (b *ctlBridge) capabilities() ctl.Capabilities {
	return ctl.Capabilities{
		LiveHost:      true,
		AttachedPanel: b.supportsAttached,
		FrameCapture:  true,
		ExplainPixel:  true,
		StateVault:    true,
		Screenshot:    true,
		Chain:         true,
		Rules:         true,
	}
}

func (b *ctlBridge) upstreamAddr() string {
	if b == nil || b.closed.Load() {
		return ""
	}
	b.upMu.Lock()
	addr := b.upAddr
	b.upMu.Unlock()
	return addr
}

func (b *ctlBridge) hasUpstream() bool { return b.upstreamAddr() != "" }

func (b *ctlBridge) onRulesChanged(active bool, needMask probe.Mask) {
	b.rulesWanted.Store(active)
	b.rulesMask.Store(uint32(needMask))
	b.requestRulePumpUpdate()
}

// requestRulePumpUpdate coalesces desired-state updates onto a single dedicated
// pump reconciler goroutine without blocking the caller (never waits on <-doneCh).
func (b *ctlBridge) requestRulePumpUpdate() {
	if b == nil {
		return
	}
	wantActive := !b.closed.Load() && b.rulesWanted.Load()
	wantAddr := ""
	if wantActive {
		wantAddr = b.upstreamAddr()
	}
	needStart := wantActive && wantAddr != ""

	b.pumpMu.Lock()
	if b.pumpClosed {
		b.pumpMu.Unlock()
		return
	}
	if needStart && !b.pumpStarted {
		b.pumpWake = make(chan struct{}, 1)
		b.pumpDone = make(chan struct{})
		b.pumpStarted = true
		go b.pumpReconcileLoop(b.pumpWake, b.pumpDone)
	}
	wake := b.pumpWake
	b.pumpMu.Unlock()

	if wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func (b *ctlBridge) stopRulePump() {
	if b == nil {
		return
	}
	b.pumpMu.Lock()
	b.pumpClosed = true
	wake := b.pumpWake
	done := b.pumpDone
	b.pumpMu.Unlock()

	if wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	if done != nil {
		<-done
	}
}

func (b *ctlBridge) pumpReconcileLoop(wakeCh, doneCh chan struct{}) {
	defer close(doneCh)

	var (
		curActive bool
		curAddr   string
		curMask   probe.Mask
		curStop   chan struct{}
		curDone   chan struct{}
	)

	stopCurrent := func() {
		if !curActive {
			return
		}
		close(curStop)
		b.pumpCliMu.Lock()
		cli := b.pumpCurCli
		b.pumpCurStop = nil
		b.pumpCurCli = nil
		b.pumpCliMu.Unlock()
		if cli != nil {
			_ = cli.Close()
		}
		<-curDone
		curActive = false
		curAddr = ""
		curMask = 0
		curStop = nil
		curDone = nil
	}

	for {
		b.pumpMu.Lock()
		stopping := b.pumpClosed
		b.pumpMu.Unlock()

		wantActive := !stopping && !b.closed.Load() && b.rulesWanted.Load()
		wantMask := probe.Mask(b.rulesMask.Load())
		wantAddr := ""
		if wantActive {
			wantAddr = b.upstreamAddr()
		}
		if wantAddr == "" {
			wantActive = false
		}

		alreadySame := curActive && wantActive && curAddr == wantAddr && (wantMask&^curMask) == 0
		if curActive && (!wantActive || !alreadySame) {
			stopCurrent()
		}
		if wantActive && !curActive {
			stopCh := make(chan struct{})
			pDone := make(chan struct{})
			b.pumpCliMu.Lock()
			b.pumpCurStop = stopCh
			b.pumpCurCli = nil
			b.pumpCliMu.Unlock()
			curActive = true
			curAddr = wantAddr
			curMask = wantMask
			curStop = stopCh
			curDone = pDone
			go b.runRuleStreamPump(wantAddr, wantMask, stopCh, pDone)
		}

		if stopping {
			stopCurrent()
			return
		}

		<-wakeCh
	}
}

func (b *ctlBridge) runRuleStreamPump(addr string, needMask probe.Mask, stopCh, doneCh chan struct{}) {
	defer close(doneCh)
	clearCli := func(cli *ctl.Client) {
		b.pumpCliMu.Lock()
		if b.pumpCurCli == cli {
			b.pumpCurCli = nil
		}
		b.pumpCliMu.Unlock()
		_ = cli.Close()
	}
	for {
		select {
		case <-stopCh:
			return
		default:
		}
		if b.closed.Load() || b.srv == nil {
			return
		}
		cli, err := ctl.Dial(addr)
		if err != nil {
			timer := time.NewTimer(100 * time.Millisecond)
			select {
			case <-stopCh:
				timer.Stop()
				return
			case <-timer.C:
				continue
			}
		}
		b.pumpCliMu.Lock()
		stillValid := b.pumpCurStop == stopCh && !b.closed.Load()
		if stillValid {
			b.pumpCurCli = cli
		}
		b.pumpCliMu.Unlock()
		if !stillValid {
			_ = cli.Close()
			return
		}
		if needMask != probe.MaskOff {
			_, _ = cli.Command("probe mask add " + formatPumpMask(needMask))
		}
		if err := cli.StartStream(50, 0); err != nil {
			clearCli(cli)
			timer := time.NewTimer(100 * time.Millisecond)
			select {
			case <-stopCh:
				timer.Stop()
				return
			case <-timer.C:
				continue
			}
		}
		var tick struct {
			Frames []probe.FrameRecord      `json:"frames"`
			Inputs []probe.InputRecord      `json:"inputs"`
			Scopes []probe.ScopeAttribution `json:"scopes"`
		}
		for {
			select {
			case <-stopCh:
				clearCli(cli)
				return
			default:
			}
			resp, err := cli.ReadNext()
			if err != nil {
				break
			}
			if !resp.OK || len(resp.Data) == 0 {
				continue
			}
			tick.Frames, tick.Inputs, tick.Scopes = tick.Frames[:0], tick.Inputs[:0], tick.Scopes[:0]
			if json.Unmarshal(resp.Data, &tick, ctl.JSONOptions()) != nil {
				continue
			}
			for _, f := range tick.Frames {
				b.srv.NotifyFrame(f)
			}
			for _, in := range tick.Inputs {
				b.srv.NotifyInput(in)
			}
			for _, sc := range tick.Scopes {
				b.srv.NotifyScope(sc)
			}
		}
		clearCli(cli)
	}
}

func formatPumpMask(m probe.Mask) string {
	if m == probe.MaskOff {
		return "off"
	}
	if m == probe.MaskAll {
		return "all"
	}
	var parts []string
	flags := []struct {
		bit  probe.Mask
		name string
	}{
		{probe.MaskFrame, "frame"},
		{probe.MaskPhases, "phases"},
		{probe.MaskJank, "jank"},
		{probe.MaskAttribution, "attribution"},
		{probe.MaskGPU, "gpu"},
		{probe.MaskMemory, "memory"},
		{probe.MaskInput, "input"},
		{probe.MaskSpans, "spans"},
	}
	for _, f := range flags {
		if m&f.bit != 0 {
			parts = append(parts, f.name)
		}
	}
	if len(parts) == 0 {
		return "frame"
	}
	return strings.Join(parts, ",")
}

func (b *ctlBridge) upstreamCommand(rawLine string) (ctl.Response, error) {
	if b == nil || b.closed.Load() {
		return ctl.Response{}, errors.New("ctl bridge: closed")
	}
	b.upMu.Lock()
	defer b.upMu.Unlock()

	if b.upAddr == "" {
		return ctl.Response{}, errors.New("ctl bridge: upstream process offline")
	}
	if b.upCli == nil {
		cli, err := ctl.Dial(b.upAddr)
		if err != nil {
			return ctl.Response{}, fmt.Errorf("ctl bridge: upstream %q offline: %w", b.upAddr, err)
		}
		b.upCli = cli
	}
	resp, err := b.upCli.Command(rawLine)
	if err != nil {
		_ = b.upCli.Close()
		b.upCli = nil
		cli, derr := ctl.Dial(b.upAddr)
		if derr != nil {
			return ctl.Response{}, fmt.Errorf("ctl bridge: upstream %q offline: %w", b.upAddr, derr)
		}
		b.upCli = cli
		resp, err = b.upCli.Command(rawLine)
		if err != nil {
			_ = b.upCli.Close()
			b.upCli = nil
			return ctl.Response{}, err
		}
	}
	return resp, nil
}

func (b *ctlBridge) fallback(rawLine string) (ctl.Response, bool, error) {
	resp, err := b.upstreamCommand(rawLine)
	if err != nil {
		return ctl.Response{}, false, err
	}
	return resp, true, nil
}

func (b *ctlBridge) forwardUpstreamJSON(cmdLine string) (any, error) {
	resp, err := b.upstreamCommand(cmdLine)
	if err != nil {
		return nil, err
	}
	if !resp.OK {
		if resp.Error != "" {
			return nil, errors.New(resp.Error)
		}
		return nil, fmt.Errorf("%s: upstream error", cmdLine)
	}
	if len(resp.Data) == 0 {
		return nil, nil
	}
	return jsontext.Value(resp.Data), nil
}

func (b *ctlBridge) snapshotLivePacketAndPixels(needPixels bool) (pkt proto.FramePacket, hasPkt bool, pix []byte, stride, w, h int, scale float32) {
	if b.h == nil {
		return pkt, false, nil, 0, 0, 0, 1
	}
	type liveSnap struct {
		pkt    proto.FramePacket
		hasPkt bool
		pix    []byte
		stride int
		w, h   int
		scale  float32
	}
	res, ran := runOnMainResult(b.h, func() liveSnap {
		var out liveSnap
		if b.h.hasPkt {
			deepCopyFramePacket(&out.pkt, &b.h.curPkt)
			out.hasPkt = true
		}
		if needPixels && len(b.h.lastPix) > 0 {
			out.pix = append([]byte(nil), b.h.lastPix...)
			out.stride, out.w, out.h, out.scale = b.h.lastStride, b.h.lastW, b.h.lastH, b.h.lastScale
		}
		return out
	})
	if ran {
		pkt, hasPkt, pix, stride, w, h, scale = res.pkt, res.hasPkt, res.pix, res.stride, res.w, res.h, res.scale
	}
	if !hasPkt && b.h.xray != nil && b.h.xray.latestPacket(&pkt) {
		hasPkt = true
	}
	if scale <= 0 {
		if pkt.Scene.Scale > 0 {
			scale = pkt.Scene.Scale
		} else {
			scale = 1
		}
	}
	return pkt, hasPkt, pix, stride, w, h, scale
}

func (b *ctlBridge) handlePixel(args []string, _ string) (any, error) {
	if len(args) < 2 {
		return nil, errors.New("usage: pixel <x> <y>")
	}
	xf, err := strconv.ParseFloat(args[0], 64)
	if err != nil {
		return nil, fmt.Errorf("invalid x %q: %w", args[0], err)
	}
	yf, err := strconv.ParseFloat(args[1], 64)
	if err != nil {
		return nil, fmt.Errorf("invalid y %q: %w", args[1], err)
	}
	x, y := float32(xf), float32(yf)

	pkt, hasPkt, pix, stride, w, h, scale := b.snapshotLivePacketAndPixels(true)
	if len(pix) == 0 && hasPkt && b.h != nil {
		if capData, capErr := b.h.captureScreenshotPixels("software"); capErr == nil && len(capData.rgba) > 0 {
			pix = capData.rgba
			stride = capData.stride
			w = capData.fullW
			h = capData.fullH
			if capData.scale > 0 {
				scale = capData.scale
			}
		}
	}
	res := ctl.ExplainPixelResult{
		X:   x,
		Y:   y,
		Hex: "#00000000",
	}
	if len(pix) > 0 && w > 0 && h > 0 {
		px := min(max(int(math.Round(float64(x*scale))), 0), w-1)
		py := min(max(int(math.Round(float64(y*scale))), 0), h-1)
		off := py*max(stride, w*4) + px*4
		if off+3 < len(pix) {
			rgba := [4]uint8{pix[off], pix[off+1], pix[off+2], pix[off+3]}
			res.RGBA = rgba
			res.Hex = fmt.Sprintf("#%02x%02x%02x%02x", rgba[0], rgba[1], rgba[2], rgba[3])
		}
	}
	if hasPkt {
		sc := &pkt.Scene
		vp := sceneDIPViewport(sc)
		for i := len(sc.Items) - 1; i >= 0; i-- {
			it := &sc.Items[i]
			r := worldItemRect(sc, i, it, vp)
			if r.Empty() || float32(r.Min.X) > x || float32(r.Max.X) < x || float32(r.Min.Y) > y || float32(r.Max.Y) < y {
				continue
			}
			var nid uint64
			if i < len(pkt.DevItemToNode) {
				nid = pkt.DevItemToNode[i]
			}
			kind, _, _ := scene.UnpackItemKind(it.Kind)
			xfIdx, _ := scene.UnpackXFFlags(it.XFFlags)
			res.Primitives = append(res.Primitives, ctl.PixelPrimHit{
				Index:     i,
				Kind:      itemKindName(kind),
				NodeID:    nid,
				Transform: xfIdx,
				Bounds:    ctl.Rect{X: float32(r.Min.X), Y: float32(r.Min.Y), W: float32(r.Dx()), H: float32(r.Dy())},
				Opacity:   it.Color0[3],
			})
			if len(res.Primitives) >= 24 {
				break
			}
		}
	}
	if b.hasUpstream() {
		if resp, err := b.upstreamCommand(fmt.Sprintf("pick %v %v", x, y)); err == nil && resp.OK && len(resp.Data) > 0 {
			var pickObj struct {
				Hit    bool   `json:"hit"`
				NodeID uint64 `json:"node_id"`
				Node   *struct {
					ID     uint64 `json:"id"`
					TestID string `json:"test_id"`
					Label  string `json:"label"`
				} `json:"node"`
			}
			var hits []struct {
				ID     uint64 `json:"id"`
				TestID string `json:"test_id"`
				Label  string `json:"label"`
			}
			if json.Unmarshal(resp.Data, &pickObj) == nil && (pickObj.Hit || pickObj.NodeID != 0 || pickObj.Node != nil) {
				nid := pickObj.NodeID
				if pickObj.Node != nil {
					if pickObj.Node.ID != 0 {
						nid = pickObj.Node.ID
					}
					res.L2TopTestID = pickObj.Node.TestID
					res.L2TopLabel = pickObj.Node.Label
				}
				if nid != 0 {
					res.L2HitIDs = []uint64{nid}
				}
			} else if json.Unmarshal(resp.Data, &hits) == nil && len(hits) > 0 {
				res.L2HitIDs = make([]uint64, len(hits))
				for i, hit := range hits {
					res.L2HitIDs[i] = hit.ID
				}
				res.L2TopTestID = hits[0].TestID
				res.L2TopLabel = hits[0].Label
			}
		}
	}
	return res, nil
}

func (b *ctlBridge) handleXrayBundle() (ctl.XrayBundle, error) {
	var out ctl.XrayBundle
	if b.hasUpstream() {
		if resp, err := b.upstreamCommand(ctl.CmdXray); err == nil && resp.OK && len(resp.Data) > 0 {
			_ = json.Unmarshal(resp.Data, &out)
		}
	}
	if b.h == nil {
		return out, nil
	}
	type hostXraySnap struct {
		backend  string
		surfaces int
		hasPkt   bool
		sum      ctl.FrameCaptureSummary
		passes   []ctl.RDGPassSummary
		tel      ctl.RenderTelemetry
		atlas    *ctl.AtlasStats
	}
	snap, ran := runOnMainResult(b.h, func() hostXraySnap {
		hs := hostXraySnap{
			backend:  b.h.resolvedBackendNameOnMain(),
			surfaces: len(b.h.wins),
			atlas:    b.h.snapshotAtlasStatsOnMain(),
		}
		if b.h.hasPkt {
			hs.hasPkt = true
			var sum ctl.FrameCaptureSummary
			if b.h.xray != nil && len(b.h.xray.list()) == 0 && !b.h.xray.userCleared.Load() {
				sum = b.h.xray.capture(&b.h.curPkt, &b.h.rdgPlan, b.h.nowFn().UnixNano())
			} else {
				sum = buildCaptureSummary(0, 0, &b.h.curPkt, &b.h.rdgPlan)
			}
			dump := buildCaptureDump(sum, &b.h.curPkt, &b.h.rdgPlan)
			hs.sum = dump.Summary
			hs.passes = dump.Passes
			t := b.h.curPkt.Telemetry
			hs.tel = ctl.RenderTelemetry{
				ItemCount:         t.ItemCount,
				ParamCount:        t.ParamCount,
				TransformCount:    t.TransformCount,
				ClipCount:         t.ClipCount,
				GlyphRunCount:     t.GlyphRunCount,
				ActiveChannels:    t.ActiveChannels,
				ActiveInteractiveLeases: t.ActiveInteractiveLeases,
				BufferAgeHits:     t.BufferAgeHits,
				CullMode:          t.CullMode,
				MemorylessDepth:   t.MemorylessDepth,
				ScratchRTBytes:    t.ScratchRTBytes,
				SnapshotBuildNS:   t.SnapshotBuildNS,
			}
		}
		return hs
	})
	if ran {
		if snap.backend != "" {
			out.Backend = snap.backend
		}
		if snap.surfaces > 0 {
			out.Surfaces = snap.surfaces
		}
		if snap.atlas != nil {
			out.Atlas = snap.atlas
		}
		if snap.hasPkt {
			out.CullMode = snap.sum.CullMode
			out.RDGMode = snap.sum.RDGMode
			out.DirtyArea = snap.sum.DirtyAreaFrac
			out.Passes = snap.passes
			out.Telemetry = snap.tel
		}
	}
	return out, nil
}

func (b *ctlBridge) handleXray(args []string, _ string) (any, error) {
	if len(args) == 0 {
		return b.handleXrayBundle()
	}
	sub := strings.ToLower(args[0])
	switch sub {
	case "now":
		if b.h != nil && b.h.xray != nil {
			type capRes struct {
				sum      ctl.FrameCaptureSummary
				captured bool
			}
			res, ran := runOnMainResult(b.h, func() capRes {
				if b.h.hasPkt {
					return capRes{
						sum:      b.h.xray.capture(&b.h.curPkt, &b.h.rdgPlan, b.h.nowFn().UnixNano()),
						captured: true,
					}
				}
				return capRes{}
			})
			if ran && res.captured {
				return res.sum, nil
			}
			if last, ok := b.h.xray.last(); ok {
				return last, nil
			}
		}
		if b.hasUpstream() {
			return b.forwardUpstreamJSON(ctl.CmdXray)
		}
		return nil, errors.New("xray: no frame available")
	case "last":
		sum, ok := b.h.xray.last()
		if !ok {
			return nil, errors.New("xray: no captures recorded")
		}
		return sum, nil
	case "list":
		return b.h.xray.list(), nil
	case "clear":
		b.h.xray.clear()
		return map[string]any{"cleared": true}, nil
	case "arm":
		b.h.xray.armCapture()
		return map[string]any{"armed": true}, nil
	case "dump":
		var id uint64
		if len(args) > 1 {
			v, err := strconv.ParseUint(args[1], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid capture id %q", args[1])
			}
			id = v
		}
		dump, ok := b.h.xray.dumpByID(id)
		if !ok {
			return nil, errors.New("xray: no matching capture found")
		}
		return dump, nil
	default:
		return nil, fmt.Errorf("unknown xray subcommand %q (expected now|last|list|dump|clear|arm)", sub)
	}
}

func (b *ctlBridge) handleCapture(args []string, _ string) (any, error) {
	if b.h == nil || b.h.xray == nil {
		return nil, errors.New("capture: host unavailable")
	}
	sub := "list"
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	switch sub {
	case "list":
		return b.h.xray.list(), nil
	case "snap":
		type snapRes struct {
			sum ctl.FrameCaptureSummary
			ok  bool
		}
		res, ran := runOnMainResult(b.h, func() snapRes {
			if b.h.hasPkt {
				return snapRes{
					sum: b.h.xray.capture(&b.h.curPkt, &b.h.rdgPlan, b.h.nowFn().UnixNano()),
					ok:  true,
				}
			}
			return snapRes{}
		})
		if !ran || !res.ok {
			return nil, errors.New("capture snap: no frame available")
		}
		return res.sum, nil
	case "scrub":
		if len(args) < 2 {
			return nil, errors.New("usage: capture scrub <id> [maxItems [maxSpans]]")
		}
		if args[1] == "exit" || args[1] == "off" {
			b.h.ExitScrub()
			return map[string]any{"scrubbing": false}, nil
		}
		id, err := strconv.ParseUint(args[1], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid capture id %q", args[1])
		}
		maxItems, maxSpans := -1, -1
		if len(args) > 2 {
			v, err := strconv.Atoi(args[2])
			if err != nil {
				return nil, fmt.Errorf("invalid item limit %q", args[2])
			}
			maxItems = v
		}
		if len(args) > 3 {
			v, err := strconv.Atoi(args[3])
			if err != nil {
				return nil, fmt.Errorf("invalid span limit %q", args[3])
			}
			maxSpans = v
		}
		if err := b.h.SetScrubState(id, maxItems, maxSpans); err != nil {
			return nil, err
		}
		return map[string]any{"scrubbing": true, "capture_id": id, "max_items": maxItems, "max_spans": maxSpans}, nil
	case "exit":
		b.h.ExitScrub()
		return map[string]any{"scrubbing": false}, nil
	case "export":
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
			return nil, errors.New("usage: capture export <path.etch-snap>")
		}
		if err := b.h.WriteSnapBundle(args[1]); err != nil {
			return nil, err
		}
		return map[string]any{"exported": args[1], "frames": b.h.RecordedFrames()}, nil
	default:
		return nil, fmt.Errorf("unknown capture subcommand %q (expected list|snap|scrub|exit|export)", sub)
	}
}

func (b *ctlBridge) handleL1(_ []string, _ string) (any, error) {
	if b.hasUpstream() {
		return b.forwardUpstreamJSON(ctl.CmdL1)
	}
	var out ctl.L1Bundle
	if b.h != nil {
		if tel, ok := b.h.LastTelemetry(); ok {
			out.Telemetry = &ctl.RenderTelemetry{
				ItemCount:         tel.ItemCount,
				ParamCount:        tel.ParamCount,
				TransformCount:    tel.TransformCount,
				ClipCount:         tel.ClipCount,
				GlyphRunCount:     tel.GlyphRunCount,
				ActiveChannels:    tel.ActiveChannels,
				ActiveInteractiveLeases: tel.ActiveInteractiveLeases,
				BufferAgeHits:     tel.BufferAgeHits,
				CullMode:          tel.CullMode,
				MemorylessDepth:   tel.MemorylessDepth,
				ScratchRTBytes:    tel.ScratchRTBytes,
				SnapshotBuildNS:   tel.SnapshotBuildNS,
			}
		}
	}
	return out, nil
}

func (b *ctlBridge) hostFallbackFrames(rawArgs string) []map[string]any {
	if b == nil || b.h == nil {
		return []map[string]any{}
	}
	limit := 240
	fields := strings.Fields(rawArgs)
	for i := 0; i < len(fields); i++ {
		a := fields[i]
		if val, ok := strings.CutPrefix(a, "--limit="); ok {
			if v, err := strconv.Atoi(val); err == nil && v > 0 {
				limit = v
			}
		} else if a == "--limit" && i+1 < len(fields) {
			i++
			if v, err := strconv.Atoi(fields[i]); err == nil && v > 0 {
				limit = v
			}
		}
	}
	if b.h.rec != nil {
		recs := b.h.rec.Recent(nil)
		if limit > 0 && len(recs) > limit {
			recs = recs[len(recs)-limit:]
		}
		if len(recs) > 0 {
			out := make([]map[string]any, 0, len(recs))
			for _, rec := range recs {
				raw, err := json.Marshal(rec, ctl.JSONOptions())
				if err != nil {
					continue
				}
				var m map[string]any
				if json.Unmarshal(raw, &m) != nil {
					continue
				}
				seq := rec.Seq
				if seq == 0 {
					seq = rec.Frame
				}
				if seq != 0 {
					if ht, ok := b.h.lookupHostTiming(seq); ok {
						cp := ht
						m["host"] = &cp
					}
				}
				out = append(out, m)
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	if recents := b.h.recentHostTimings(limit); len(recents) > 0 {
		out := make([]map[string]any, len(recents))
		for i := range recents {
			cp := recents[i]
			out[i] = map[string]any{
				"Frame":     cp.FrameSeq,
				"Draws":     cp.HostDraws,
				"Instances": cp.HostInstances,
				"host":      &cp,
			}
		}
		return out
	}
	return []map[string]any{}
}

func (b *ctlBridge) handleFrames(_ []string, rawArgs string) (any, error) {
	if !b.hasUpstream() {
		return b.hostFallbackFrames(rawArgs), nil
	}
	cmd := "frames"
	if s := strings.TrimSpace(rawArgs); s != "" {
		cmd += " " + s
	}
	resp, err := b.upstreamCommand(cmd)
	if err != nil {
		if fb := b.hostFallbackFrames(rawArgs); len(fb) > 0 {
			return fb, nil
		}
		return nil, err
	}
	if !resp.OK {
		if fb := b.hostFallbackFrames(rawArgs); len(fb) > 0 {
			return fb, nil
		}
		if resp.Error != "" {
			return nil, errors.New(resp.Error)
		}
		return nil, errors.New("upstream frames failed")
	}
	var items []map[string]any
	if err := json.Unmarshal(resp.Data, &items); err != nil {
		return jsontext.Value(resp.Data), nil
	}
	if len(items) == 0 {
		return b.hostFallbackFrames(rawArgs), nil
	}
	if b.h != nil {
		for i := range items {
			var seq uint64
			if v, ok := items[i]["Frame"].(float64); ok && v > 0 {
				seq = uint64(v)
			} else if v, ok := items[i]["Seq"].(float64); ok && v > 0 {
				seq = uint64(v)
			}
			if seq != 0 {
				if ht, ok := b.h.lookupHostTiming(seq); ok {
					cp := ht
					items[i]["host"] = &cp
				}
			}
		}
	}
	return items, nil
}

func (b *ctlBridge) handleJank(args []string, rawArgs string) (any, error) {
	if len(args) > 0 && strings.EqualFold(args[0], "bundle") {
		return b.handleJankBundle(args[1:])
	}
	line := ctl.CmdJank
	if s := strings.TrimSpace(rawArgs); s != "" {
		line += " " + s
	}
	return b.forwardUpstreamJSON(line)
}

func (b *ctlBridge) handleJankBundle(args []string) (any, error) {
	limit := 32
	for i := 0; i < len(args); i++ {
		a := args[i]
		if val, ok := strings.CutPrefix(a, "--limit="); ok {
			v, err := strconv.Atoi(val)
			if err != nil || v < 0 {
				return nil, fmt.Errorf("invalid --limit %q", val)
			}
			limit = v
		} else if a == "--limit" && i+1 < len(args) {
			i++
			v, err := strconv.Atoi(args[i])
			if err != nil || v < 0 {
				return nil, fmt.Errorf("invalid --limit %q", args[i])
			}
			limit = v
		}
	}
	var out ctl.JankBundleResult
	if b.hasUpstream() {
		if resp, err := b.upstreamCommand(fmt.Sprintf("%s bundle --limit %d", ctl.CmdJank, limit)); err == nil && resp.OK && len(resp.Data) > 0 {
			_ = json.Unmarshal(resp.Data, &out)
		}
	}
	if b.h != nil {
		captures := b.h.xray.list()
		for i := range out.Frames {
			f := &out.Frames[i]
			if ht, ok := b.h.lookupHostTiming(f.Seq); ok {
				cp := ht
				f.Host = &cp
			} else if ht, ok := b.h.lookupHostTiming(f.Frame); ok {
				cp := ht
				f.Host = &cp
			}
			if f.CaptureID == 0 && len(captures) > 0 {
				if c := matchCaptureForJank(f.Frame, f.TimestampNS, captures); c != nil {
					f.CaptureID = c.CaptureID
				}
			}
		}
	}
	return out, nil
}

const (
	jankCaptureMatchMaxDeltaNS = int64(250 * time.Millisecond)
	jankCaptureSeqTieWindowNS  = int64(2 * time.Millisecond)
)

func matchCaptureForJank(frameSeq uint64, tsNS int64, captures []ctl.FrameCaptureSummary) *ctl.FrameCaptureSummary {
	if len(captures) == 0 || tsNS <= 0 {
		return nil
	}
	bestIdx := -1
	bestDiff := int64(-1)
	bestSeqMatch := false
	for i := range captures {
		cts := captures[i].ClientTimestampNS
		if cts <= 0 {
			cts = captures[i].TimestampNS
		}
		if cts <= 0 {
			continue
		}
		d := cts - tsNS
		if d < 0 {
			d = -d
		}
		if d > jankCaptureMatchMaxDeltaNS {
			continue
		}
		seqMatch := frameSeq != 0 && captures[i].FrameSeq == frameSeq
		if bestIdx < 0 {
			bestIdx, bestDiff, bestSeqMatch = i, d, seqMatch
			continue
		}
		// Prefer closer timestamp; break near-ties (<= 2ms) with exact FrameSeq match.
		if seqMatch && !bestSeqMatch && d <= bestDiff+jankCaptureSeqTieWindowNS {
			bestIdx, bestDiff, bestSeqMatch = i, d, true
		} else if (!bestSeqMatch || seqMatch) && d < bestDiff {
			bestIdx, bestDiff, bestSeqMatch = i, d, seqMatch
		} else if bestSeqMatch && !seqMatch && d+jankCaptureSeqTieWindowNS < bestDiff {
			bestIdx, bestDiff, bestSeqMatch = i, d, false
		}
	}
	if bestIdx < 0 {
		return nil
	}
	return &captures[bestIdx]
}

func (b *ctlBridge) handleAudit(args []string, rawArgs string) (any, error) {
	if len(args) == 0 {
		return b.handleAuditAll()
	}
	switch strings.ToLower(args[0]) {
	case "parity":
		return b.handleAuditParity(args[1:], rawArgs)
	case "all":
		return b.handleAuditAll()
	default:
		line := ctl.CmdAudit
		if s := strings.TrimSpace(rawArgs); s != "" {
			line += " " + s
		}
		return b.forwardUpstreamJSON(line)
	}
}

func (b *ctlBridge) handleAuditAll() (ctl.AuditAllResult, error) {
	var out ctl.AuditAllResult
	if b.hasUpstream() {
		resp, err := b.upstreamCommand(ctl.CmdAudit + " all")
		if err != nil {
			return out, err
		}
		if !resp.OK {
			if resp.Error != "" {
				return out, errors.New(resp.Error)
			}
			return out, errors.New("audit all: upstream error")
		}
		if len(resp.Data) > 0 {
			_ = json.Unmarshal(resp.Data, &out)
		}
	}
	if parityAny, err := b.handleAuditParity(nil, ""); err == nil {
		if parity, ok := parityAny.(ctl.AuditParityResult); ok {
			out.Parity = &parity
		}
	}
	return out, nil
}

func (b *ctlBridge) handleVault(args []string, _ string) (any, error) {
	sub := "list"
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	switch sub {
	case "list":
		res := vaultStatusResult{Keys: []string{}}
		if b.h == nil || b.h.vault == nil {
			return res, nil
		}
		entries := b.h.vault.GetAll()
		slices.SortFunc(entries, func(a, c proto.StateEntry) int { return strings.Compare(a.Key, c.Key) })
		res.KeyCount, res.TotalBytes = b.h.vault.Stats()
		res.Keys = make([]string, len(entries))
		res.Entries = make([]vaultListEntry, len(entries))
		for i, e := range entries {
			res.Keys[i] = e.Key
			res.Entries[i] = vaultListEntry{Key: e.Key, Bytes: len(e.Value)}
		}
		return res, nil
	case "clear":
		if b.h != nil {
			b.h.ClearStateVault()
		}
		return vaultStatusResult{Keys: []string{}, Cleared: true}, nil
	default:
		return nil, fmt.Errorf("unknown vault subcommand %q (expected list|clear)", sub)
	}
}

func (b *ctlBridge) handleMount(args []string, rawArgs string) (any, error) {
	sub := "get"
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	switch sub {
	case "get":
		b.mountMu.RLock()
		mc, getFn := b.mount, b.getMount
		b.mountMu.RUnlock()
		if getFn != nil {
			mc = getFn()
		}
		return mc, nil
	case "set":
		if len(args) < 2 {
			return nil, errors.New("usage: mount set <json ctl.MountConfig>")
		}
		idx := strings.Index(strings.ToLower(rawArgs), "set")
		payload := ""
		if idx >= 0 {
			payload = strings.TrimSpace(rawArgs[idx+len("set"):])
		}
		if payload == "" {
			return nil, errors.New("usage: mount set <json ctl.MountConfig>")
		}
		var mc ctl.MountConfig
		if err := json.Unmarshal([]byte(payload), &mc); err != nil {
			return nil, fmt.Errorf("invalid mount config JSON: %w", err)
		}
		switch mc.Mode {
		case ctl.MountInWindow, ctl.MountDetachedWindow:
		case ctl.MountAttachedPanel:
			if !b.supportsAttached {
				return nil, errors.New("mount: attached_panel not supported by backend")
			}
			if mc.Edge == "" {
				mc.Edge = "right"
			}
		default:
			return nil, fmt.Errorf("mount: invalid mount mode %q", mc.Mode)
		}
		if mc.Edge != "" {
			edge := strings.ToLower(strings.TrimSpace(mc.Edge))
			switch edge {
			case "left", "right", "top", "bottom":
				mc.Edge = edge
			default:
				return nil, fmt.Errorf("mount: invalid edge %q", mc.Edge)
			}
		}
		if mc.Width < 0 || mc.Height < 0 {
			return nil, errors.New("mount: width and height must be non-negative")
		}
		b.mountMu.Lock()
		onFn := b.onMount
		b.mount = mc
		b.mountMu.Unlock()
		if onFn != nil {
			actual, err := onFn(mc)
			if err != nil {
				return nil, err
			}
			b.mountMu.Lock()
			b.mount = actual
			b.mountMu.Unlock()
			return actual, nil
		}
		return mc, nil
	default:
		return nil, fmt.Errorf("unknown mount subcommand %q (expected get|set)", sub)
	}
}

func (b *ctlBridge) handleInput(args []string, rawArgs string) (any, error) {
	if b == nil || b.h == nil {
		return nil, errors.New("input: host unavailable")
	}

	dispatchHost := func(ev driver.SurfaceEvent) (driver.EventOutcome, error) {
		started := time.Now()
		type hostInterceptRes struct {
			consumed bool
			out      driver.EventOutcome
		}
		intercepted, ran := runOnMainResult(b.h, func() hostInterceptRes {
			out, ok := b.h.interceptHostSurfaceEvent(ev)
			return hostInterceptRes{consumed: ok, out: out}
		})
		if !ran {
			return driver.OutcomeIgnored, errors.New("input: main thread unavailable")
		}
		var out driver.EventOutcome
		if intercepted.consumed {
			out = intercepted.out
		} else {
			out = b.h.forwardSurfaceEventSync(1, ev)
		}
		dur := time.Since(started)
		if b.h.rec != nil && b.h.rec.Has(probe.MaskInput) {
			b.h.rec.RecordInput(probe.InputRecord{
				Timestamp: ev.Timestamp,
				Duration:  dur,
				Kind:      uint8(ev.Kind),
				Outcome:   uint8(out),
				X:         float32(ev.X),
				Y:         float32(ev.Y),
			})
		}
		if b.srv != nil {
			b.srv.RecordInjectedInput(ev, out, dur)
		}
		return out, nil
	}

	queryNodes := func() ([]ctl.NodeTargetCandidate, error) {
		if !b.hasUpstream() {
			return nil, errors.New("upstream tree unavailable")
		}
		resp, err := b.upstreamCommand("tree")
		if err != nil {
			return nil, fmt.Errorf("query tree: %w", err)
		}
		if !resp.OK {
			if resp.Error != "" {
				return nil, fmt.Errorf("tree error: %s", resp.Error)
			}
			return nil, errors.New("tree query failed")
		}
		var nodes []ctl.NodeTargetCandidate
		if err := json.Unmarshal(resp.Data, &nodes); err != nil {
			return nil, fmt.Errorf("decode tree: %w", err)
		}
		return nodes, nil
	}

	viewportSize := func() (float64, float64) {
		type vpRes struct{ w, h float64 }
		res, ok := runOnMainResult(b.h, func() vpRes {
			if win := b.h.primaryWindowOnMain(); win != nil {
				if surf := win.Surface(); surf != nil {
					sw, sh, _ := surf.Size()
					if sw > 0 && sh > 0 {
						return vpRes{w: sw, h: sh}
					}
				}
			}
			if b.h.hasPkt && b.h.curPkt.Scene.LayoutWidth > 0 && b.h.curPkt.Scene.LayoutHeight > 0 {
				return vpRes{w: float64(b.h.curPkt.Scene.LayoutWidth), h: float64(b.h.curPkt.Scene.LayoutHeight)}
			}
			return vpRes{}
		})
		if !ok {
			return 0, 0
		}
		return res.w, res.h
	}

	tryMenuShortcut := func(k input.Key, mods input.Modifiers, roles bool) bool {
		menus := b.h.cachedMenusForWin(1)
		if len(menus) == 0 {
			return false
		}
		id, ok := ctl.MatchMenuShortcut(menus, k, mods, roles)
		if !ok {
			return false
		}
		b.h.MenuItemClicked(id)
		return true
	}

	handleLog := func(logArgs []string, logRaw string) (any, error) {
		_, clearLog, err := ctl.ParseInputLogArgs(logArgs)
		if err != nil {
			return nil, err
		}
		if clearLog {
			if b.hasUpstream() {
				_, _ = b.upstreamCommand(ctl.CmdInput + " log clear")
			}
			if b.srv != nil {
				return b.srv.HandleInputLog(logArgs)
			}
			return ctl.ExplainInputResult{Events: []ctl.InputEventRecord{}}, nil
		}
		if b.hasUpstream() {
			line := ctl.CmdInput + " log"
			if s := strings.TrimSpace(logRaw); s != "" && len(logArgs) > 0 {
				line = ctl.CmdInput + " " + s
			}
			if resp, uerr := b.upstreamCommand(line); uerr == nil && resp.OK && len(resp.Data) > 0 {
				var upRes ctl.ExplainInputResult
				if json.Unmarshal(resp.Data, &upRes) == nil && len(upRes.Events) > 0 {
					return upRes, nil
				}
			}
		}
		if b.srv != nil {
			return b.srv.HandleInputLog(logArgs)
		}
		return ctl.ExplainInputResult{Events: []ctl.InputEventRecord{}}, nil
	}

	return ctl.ExecuteInputCommand(args, rawArgs, ctl.InputExecDeps{
		Dispatch:        dispatchHost,
		Nodes:           queryNodes,
		Viewport:        viewportSize,
		TryMenuShortcut: tryMenuShortcut,
		HandleLog:       handleLog,
	})
}

func (b *ctlBridge) handleHighlight(args []string, _ string) (any, error) {
	if len(args) == 0 {
		return nil, errors.New("usage: highlight <node-id|clear|off>")
	}
	arg := strings.TrimSpace(args[0])
	if strings.EqualFold(arg, "clear") || strings.EqualFold(arg, "off") {
		if b.h != nil {
			b.h.postMain(func() {
				if b.h.mount != nil {
					if st := b.h.mount.Store(); st != nil {
						st.SelectNode(0)
						st.HoverNode(0)
					}
				}
				b.h.scheduleOverlayComposite()
			})
		}
		return map[string]any{"cleared": true}, nil
	}
	id, err := strconv.ParseUint(arg, 10, 64)
	if err != nil || id == 0 {
		return nil, fmt.Errorf("invalid node id %q (usage: highlight <node-id|clear|off>)", arg)
	}
	var payload pickNodePayload
	payload.ID = id
	found := false
	if b.h != nil && b.h.mount != nil {
		if st := b.h.mount.Store(); st != nil {
			if n, ok := st.GetNode(id); ok {
				payload.TestID = n.TestID
				payload.Label = n.Text
				payload.Bounds = ctl.Rect{X: float32(n.Bounds.X), Y: float32(n.Bounds.Y), W: float32(n.Bounds.W), H: float32(n.Bounds.H)}
				payload.ScreenBounds = ctl.Rect{X: float32(n.ScreenBounds.X), Y: float32(n.ScreenBounds.Y), W: float32(n.ScreenBounds.W), H: float32(n.ScreenBounds.H)}
				found = true
			}
		}
	}
	if !found && b.hasUpstream() {
		if resp, uerr := b.upstreamCommand("tree"); uerr == nil && resp.OK && len(resp.Data) > 0 {
			var nodes []pickNodePayload
			if json.Unmarshal(resp.Data, &nodes) == nil {
				for _, n := range nodes {
					if n.ID == id {
						payload = n
						found = true
						break
					}
				}
			}
		}
	}
	if b.h != nil {
		b.h.postMain(func() {
			if b.h.mount != nil {
				if st := b.h.mount.Store(); st != nil {
					st.SelectNode(id)
				}
			}
			b.h.scheduleOverlayComposite()
		})
	}
	if !found {
		return map[string]any{"id": id, "highlighted": id}, nil
	}
	return payload, nil
}

var _ = geom.RectF{}
