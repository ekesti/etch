package rt

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

type surfaceDevState struct {
	mu           sync.Mutex
	ctlUnsubs    []func()
	lastAreaFrac float32
	lastWake     probe.WakeReason
	lastDirty    uint8
	hasBaseEnv   bool
	baseEnv      input.Env
	baseScale    float32
}

// Renderer returns the L0 gpu.Renderer bound to this Surface (may be nil).
func (s *Surface) Renderer() gpu.Renderer {
	if s == nil {
		return nil
	}
	s.rendererMu.Lock()
	r := s.renderer
	s.rendererMu.Unlock()
	return r
}

func (s *Surface) ensureDev() *surfaceDevState {
	if s.dev == nil {
		s.dev = &surfaceDevState{}
	}
	return s.dev
}

// AttachDevControl registers L1 ctl commands (l1, xray, pixel, env, motion)
// on the active ctl.Server when present, and cleans up on DetachDev.
func (s *Surface) AttachDevControl() {
	if s == nil || ctl.Active() == nil {
		return
	}
	d := s.ensureDev()
	d.mu.Lock()
	if len(d.ctlUnsubs) > 0 {
		d.mu.Unlock()
		return
	}
	d.mu.Unlock()

	var unsubs []func()
	unsubs = append(unsubs,
		ctl.RegisterHooks(ctl.Hooks{
			Info: func() ctl.RuntimeInfo {
				return ctl.RuntimeInfo{
					Backend:  s.backendName(),
					Surfaces: 1,
				}
			},
			SnapshotMemory: func(includeGoMemStats bool) probe.MemSample {
				out, err := s.runOnSurfaceCtl(func() (any, error) {
					var ms probe.MemSample
					if includeGoMemStats {
						probe.FillGoMemStats(&ms)
					}
					s.residencyMu.Lock()
					ms.ResidencyTier = uint8(s.residency.Tier())
					s.residencyMu.Unlock()
					if s.hitIdx != nil {
						ms.HitRegions = uint32(s.hitIdx.Len())
					}
					return ms, nil
				})
				if err != nil {
					var ms probe.MemSample
					if includeGoMemStats {
						probe.FillGoMemStats(&ms)
					}
					return ms
				}
				return out.(probe.MemSample)
			},
		}),
		ctl.RegisterCommand(ctl.CmdL1, func(_ []string) (any, error) {
			return s.runOnSurfaceCtl(func() (any, error) {
				return s.DevL1Bundle(), nil
			})
		}),
		ctl.RegisterCommand(ctl.CmdXray, func(_ []string) (any, error) {
			return s.runOnSurfaceCtl(func() (any, error) {
				return s.DevXrayBundle(), nil
			})
		}),
		ctl.RegisterCommand(ctl.CmdPixel, func(args []string) (any, error) {
			if len(args) < 2 {
				return nil, errors.New("usage: pixel <x> <y>")
			}
			x, err := strconv.ParseFloat(args[0], 32)
			if err != nil {
				return nil, fmt.Errorf("invalid x %q: %w", args[0], err)
			}
			y, err := strconv.ParseFloat(args[1], 32)
			if err != nil {
				return nil, fmt.Errorf("invalid y %q: %w", args[1], err)
			}
			return s.runOnSurfaceCtl(func() (any, error) {
				res, sampled := s.devExplainPixel(float32(x), float32(y))
				if !sampled && s.width > 0 && s.height > 0 {
					if rgba, ok := s.samplePixelOffscreenSoftware(float32(x), float32(y)); ok {
						res.RGBA = rgba
						res.Hex = fmt.Sprintf("#%02X%02X%02X%02X", rgba[0], rgba[1], rgba[2], rgba[3])
					}
				}
				return res, nil
			})
		}),
		ctl.RegisterCommand("env", func(args []string) (any, error) {
			return s.handleCtlEnv(args)
		}),
		ctl.RegisterCommand("motion", func(args []string) (any, error) {
			return s.handleCtlMotion(args)
		}),
	)

	d.mu.Lock()
	d.ctlUnsubs = append(d.ctlUnsubs, unsubs...)
	d.mu.Unlock()
}

// DetachDev unregisters any ctl commands/hooks registered by this Surface.
func (s *Surface) DetachDev() {
	if s == nil || s.dev == nil {
		return
	}
	d := s.dev
	d.mu.Lock()
	unsubs := append([]func(){}, d.ctlUnsubs...)
	d.ctlUnsubs = nil
	d.mu.Unlock()
	for _, fn := range unsubs {
		if fn != nil {
			fn()
		}
	}
}

func (s *Surface) runOnSurfaceCtl(fn func() (any, error)) (any, error) {
	if s == nil {
		return nil, errors.New("rt: nil surface")
	}
	c := s.connPtr.Load()
	if c == nil || c.Post == nil {
		return fn()
	}
	type res struct {
		v   any
		err error
	}
	ch := make(chan res, 1)
	c.Post(func() {
		v, err := fn()
		ch <- res{v: v, err: err}
	})
	select {
	case out := <-ch:
		return out.v, out.err
	case <-time.After(1500 * time.Millisecond):
		return nil, errors.New("rt: surface control request timed out")
	}
}

func (s *Surface) backendName() string {
	s.rendererMu.Lock()
	r := s.renderer
	if r == nil {
		s.rendererMu.Unlock()
		return "none"
	}
	backend := r.Caps().Backend
	s.rendererMu.Unlock()
	switch backend {
	case gpu.BackendMetal:
		return "metal"
	case gpu.BackendVulkan:
		return "vulkan"
	case gpu.BackendD3D12:
		return "d3d12"
	case gpu.BackendSoftware:
		return "software"
	default:
		return "unknown"
	}
}

func (s *Surface) recordProbeStepFrame(
	now time.Duration,
	totalStart time.Time,
	animDur, compileDur, renderDur, presentDur, accessDur time.Duration,
	hadCommits, bankChanged bool,
	mutated int,
	damage geom.RectF,
) {
	rec := probe.Default()
	if rec == nil || !rec.Enabled() {
		return
	}
	d := s.ensureDev()
	var phases [probe.PhaseCount]time.Duration
	phases[probe.PhaseAnimate] = animDur
	phases[probe.PhaseCompile] = compileDur
	phases[probe.PhaseGPUEncode] = renderDur
	phases[probe.PhaseGPUPresent] = presentDur
	phases[probe.PhaseAccess] = accessDur

	activeCh, hoverLeases := s.bank.ActiveCounts()
	var wake probe.WakeReason
	var dirtyMask uint8
	if bankChanged || mutated > 0 || activeCh > 0 {
		wake = probe.WakeMotion
		dirtyMask |= 1 << 0
	}
	if hadCommits || damage.W > 0 {
		if wake == probe.WakeNone {
			wake = probe.WakeDirty
		}
		dirtyMask |= 1 << 1
	}
	if wake == probe.WakeNone {
		wake = probe.WakeExplicit
	}
	if s.LastStats.FullDamage {
		dirtyMask |= 1 << 2
	}

	d.mu.Lock()
	d.lastWake = wake
	d.lastDirty = dirtyMask
	d.mu.Unlock()

	s.residencyMu.Lock()
	rawTier := s.residency.Tier()
	s.residencyMu.Unlock()
	var tier uint8
	if rawTier > 0 {
		tier = uint8(rawTier)
	}

	var flags probe.FrameFlags
	if rec.Overlay() != probe.OverlayOff {
		flags |= probe.FrameFlagOverlayActive
	}

	rec.Record(probe.FrameRecord{
		Frame:             s.FramesRendered,
		Timestamp:         now,
		Total:             time.Since(totalStart),
		Phases:            phases,
		DirtyMask:         dirtyMask,
		Wake:              wake,
		Flags:             flags,
		ResidencyTier:     tier,
		Draws:             s.LastStats.Draws,
		Instances:         s.LastStats.Instances,
		UploadedBytes:     s.LastStats.UploadedBytes,
		DamageRects:       s.LastStats.DamageRects,
		BlurPasses:        s.LastStats.BlurPasses,
		FullDamage:        s.LastStats.FullDamage,
		ItemCount:         uint32(len(s.workScene.Items)),
		ParamCount:        uint32(len(s.workScene.Params)),
		TransformCount:    uint32(len(s.workScene.Transforms)),
		ClipCount:         uint32(len(s.workScene.Clips)),
		ActiveChannels:    uint32(activeCh),
		ActiveInteractiveLeases: uint32(hoverLeases),
		BufferAgeHits:     s.bufferAgeHits,
		CullMode:          uint8(s.plan.CullMode),
		MemorylessDepth:   boolU8(s.plan.Mode == gpu.RDGLowerTBDRMemoryless),
		ScratchRTBytes:    uint64(s.plan.ScratchBytesUsed),
	})
}

func (s *Surface) recordProbeInput(ev input.SurfaceEvent, started time.Time, outcome input.EventOutcome, hitNode uint64, hoverChg, pressChg, focusChg, needsL2 bool) {
	rec := probe.Default()
	if rec == nil || !rec.Has(probe.MaskInput) {
		return
	}
	var flags probe.InputFlags
	if hitNode != 0 {
		flags |= probe.InputFlagHasHit
	}
	if needsL2 {
		flags |= probe.InputFlagNeedsL2
	}
	if hoverChg {
		flags |= probe.InputFlagHoverChanged
	}
	if pressChg {
		flags |= probe.InputFlagPressChanged
	}
	if focusChg {
		flags |= probe.InputFlagFocusChanged
	}
	var capID, focID uint64
	if s.router != nil {
		capID = s.router.Captured()
		focID = s.router.Focused()
	}
	rec.RecordInput(probe.InputRecord{
		Timestamp: ev.Timestamp,
		Duration:  time.Since(started),
		Kind:      uint8(ev.Kind),
		Flags:     flags,
		Outcome:   uint8(outcome),
		X:         float32(ev.X),
		Y:         float32(ev.Y),
		HitNodeID: hitNode,
		Captured:  capID,
		Focused:   focID,
	})
}

func boolU8(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}

func channelKindName(k ChannelKind) string {
	switch k {
	case ChanConst:
		return "const"
	case ChanSpring:
		return "spring"
	case ChanTween:
		return "tween"
	case ChanTransition:
		return "transition"
	case ChanScroll:
		return "scroll"
	case ChanExpr:
		return "expr"
	default:
		return "unknown"
	}
}

func (b *ChannelBank) inspectTracks() []ctl.L1MotionTrack {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.slots) <= 1 {
		return nil
	}
	var out []ctl.L1MotionTrack
	for slot := 1; slot < len(b.slots); slot++ {
		sl := &b.slots[slot]
		if !sl.alive {
			continue
		}
		tr := ctl.L1MotionTrack{
			Kind:   channelKindName(sl.kind),
			Slot:   uint32(slot),
			Gen:    uint16(sl.gen),
			Active: sl.active,
			Value:  sl.value,
			Target: sl.value,
		}
		switch sl.kind {
		case ChanSpring:
			tr.Target = float32(sl.spring.Target())
			tr.Velocity = float32(sl.spring.Velocity())
		case ChanTween:
			tr.Target = sl.tween.Target()
		case ChanTransition:
			tr.Target = sl.trans.Target()
		case ChanScroll:
			if int(sl.scrollIdx) > 0 && int(sl.scrollIdx) < len(b.scrolls) {
				sc := &b.scrolls[sl.scrollIdx]
				tr.Target = sc.Target()
				tr.Velocity = sc.Velocity()
				tr.Bouncing = sc.Bouncing()
			}
		}
		out = append(out, tr)
	}
	return out
}

func (s *Surface) collectTelemetry() ctl.RenderTelemetry {
	var glyphRuns uint32
	for i := range s.workScene.Items {
		k, _, _ := scene.UnpackItemKind(s.workScene.Items[i].Kind)
		if k == scene.KindGlyphRun {
			glyphRuns++
		}
	}
	ac, hl := s.bank.ActiveCounts()
	activeCh, leases := uint32(ac), uint32(hl)
	return ctl.RenderTelemetry{
		ItemCount:         uint32(len(s.workScene.Items)),
		ParamCount:        uint32(len(s.workScene.Params)),
		TransformCount:    uint32(len(s.workScene.Transforms)),
		ClipCount:         uint32(len(s.workScene.Clips)),
		GlyphRunCount:     glyphRuns,
		ActiveChannels:    activeCh,
		ActiveInteractiveLeases: leases,
		BufferAgeHits:     s.bufferAgeHits,
		CullMode:          uint8(s.plan.CullMode),
		MemorylessDepth:   boolU8(s.plan.Mode == gpu.RDGLowerTBDRMemoryless),
		ScratchRTBytes:    uint64(s.plan.ScratchBytesUsed),
	}
}

func (s *Surface) sceneStoreStats() *ctl.SceneStoreStats {
	return &ctl.SceneStoreStats{
		Segments:       len(s.store.byID),
		OrderLen:       len(s.store.order),
		StoreVersion:   s.workScene.StoreVersion,
		FullPoolDirty:  s.workScene.FullPoolDirty,
		DirtyItemRange: len(s.workScene.DirtyItemRanges),
	}
}

func (s *Surface) samplePixelOffscreenSoftware(x, y float32) ([4]uint8, bool) {
	if s == nil || s.width <= 0 || s.height <= 0 {
		return [4]uint8{}, false
	}
	sc := max(s.scale, 1)
	pw, ph := physPixels(s.width, sc), physPixels(s.height, sc)
	if pw <= 0 || ph <= 0 {
		return [4]uint8{}, false
	}
	sr, err := NewOffscreenRenderer("software", pw, ph, sc)
	if err != nil || sr == nil {
		return [4]uint8{}, false
	}
	defer sr.Destroy()

	snap := s.workScene
	snap.DirtyRects = nil
	snap.FullPoolDirty = true
	if snap.LayoutWidth <= 0 {
		snap.LayoutWidth = s.width
	}
	if snap.LayoutHeight <= 0 {
		snap.LayoutHeight = s.height
	}
	if snap.Scale <= 0 {
		snap.Scale = sc
	}

	var plan gpu.RDGPlan
	var rdg gpu.RDGCompiler
	vp := geom.RectF{W: float64(snap.LayoutWidth), H: float64(snap.LayoutHeight)}
	rdg.Compile(&snap, sr.Caps(), scene.CullCPU, vp, &plan)
	if _, err := sr.Render(&snap, &plan, s.ResolvedResources()); err != nil {
		return [4]uint8{}, false
	}
	var pix []byte
	rw, rh, buf := gpu.ReadbackPixels(sr, pw, ph, &pix)
	if len(buf) == 0 || rw <= 0 || rh <= 0 {
		return [4]uint8{}, false
	}
	px := min(max(int(math.Floor(float64(x*sc))), 0), rw-1)
	py := min(max(int(math.Floor(float64(y*sc))), 0), rh-1)
	off := (py*rw + px) * 4
	if off+3 >= len(buf) {
		return [4]uint8{}, false
	}
	return [4]uint8{buf[off], buf[off+1], buf[off+2], buf[off+3]}, true
}
