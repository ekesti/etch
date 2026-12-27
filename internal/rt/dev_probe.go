package rt

import (
	"context"
	"encoding/json/v2"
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
	xray         *XrayStore
	scrubActive  bool
	scrubID      uint64
	scrubMaxItem int
	scrubMaxSpan int
	scrubFrame   XrayFrame
	scrubScene   scene.GPUScene
	ctlRunner    func(func() (any, error)) (any, error)
}

// SetCtlRunner installs an optional thread-affinity wrapper used by
// runOnSurfaceCtl when s is running headlessly without a window Conn.Post.
func (s *Surface) SetCtlRunner(fn func(func() (any, error)) (any, error)) {
	if s == nil {
		return
	}
	d := s.ensureDev()
	d.mu.Lock()
	d.ctlRunner = fn
	d.mu.Unlock()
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
	if d.xray == nil {
		d.xray = NewXrayStore()
	}
	xrayStore := d.xray
	d.mu.Unlock()

	var unsubs []func()
	unsubs = append(unsubs,
		ctl.RegisterTargetHooks(s.WindowID, ctl.Hooks{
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
			EnrichJank: func(jb *ctl.JankBundleResult) {
				if jb == nil || xrayStore == nil {
					return
				}
				captures := xrayStore.List()
				if len(captures) == 0 {
					return
				}
				for i := range jb.Frames {
					f := &jb.Frames[i]
					if f.CaptureID == 0 {
						if c := MatchCaptureForJank(f.Frame, f.TimestampNS, captures); c != nil {
							f.CaptureID = c.CaptureID
						}
					}
				}
			},
		}),
		ctl.RegisterTargetCommand(s.WindowID, ctl.CmdL1, func(_ []string) (any, error) {
			return s.runOnSurfaceCtl(func() (any, error) {
				return s.DevL1Bundle(), nil
			})
		}),
		ctl.RegisterTargetCommand(s.WindowID, ctl.CmdXray, func(args []string) (any, error) {
			return HandleXrayCommand(args, XrayCommandDeps{
				Store: xrayStore,
				Bundle: func() (ctl.XrayBundle, error) {
					v, err := s.runOnSurfaceCtl(func() (any, error) {
						if xrayStore != nil && len(xrayStore.List()) == 0 && !xrayStore.UserCleared() && (s.FramesRendered > 0 || len(s.workScene.Items) > 0) {
							xrayStore.Capture(s.FramesRendered, s.lastStepNow.Nanoseconds(), s.plan.CullMode, &s.workScene, s.workSceneDevNodes(), &s.plan, time.Now().UnixNano())
						}
						return s.DevXrayBundle(), nil
					})
					if err != nil {
						return ctl.XrayBundle{}, err
					}
					return v.(ctl.XrayBundle), nil
				},
				CaptureNow: func() (ctl.FrameCaptureSummary, bool, error) {
					return s.captureXrayNowCtl(xrayStore)
				},
			})
		}),
		ctl.RegisterTargetCommand(s.WindowID, ctl.CmdCapture, func(args []string) (any, error) {
			return HandleCaptureCommand(args, CaptureCommandDeps{
				Store: xrayStore,
				Snap: func() (ctl.FrameCaptureSummary, bool, error) {
					return s.captureXrayNowCtl(xrayStore)
				},
				SetScrub:  s.SetScrubState,
				ExitScrub: s.ExitScrub,
			})
		}),
		ctl.RegisterTargetRawCommand(s.WindowID, ctl.CmdScreenshot, func(args []string, rawArgs string) (any, error) {
			return ExecuteScreenshot(context.Background(), args, rawArgs, ScreenshotDeps{
				ResolveNodeBounds: func(nodeID uint64) (ctl.Rect, error) {
					srv := ctl.Active()
					if srv == nil {
						return ctl.Rect{}, errors.New("screenshot: control server unavailable for --node crop")
					}
					resp := srv.ExecCommand("tree")
					if !resp.OK {
						if resp.Error != "" {
							return ctl.Rect{}, fmt.Errorf("screenshot: tree error: %s", resp.Error)
						}
						return ctl.Rect{}, errors.New("screenshot: tree query failed")
					}
					return ResolveNodeBoundsFromTreeJSON(resp.Data, nodeID)
				},
				CapturePixels: func(ctx context.Context, reqBackend string, scaleOverride float32) (ScreenshotCapture, error) {
					rgba, stride, fullW, fullH, sc, backend, seq, err := s.CaptureRGBA(ctx, reqBackend, scaleOverride)
					if err != nil {
						return ScreenshotCapture{}, err
					}
					return ScreenshotCapture{
						RGBA:    rgba,
						Stride:  stride,
						FullW:   fullW,
						FullH:   fullH,
						Scale:   sc,
						Backend: backend,
						Seq:     seq,
					}, nil
				},
			})
		}),
		ctl.RegisterTargetCommand(s.WindowID, ctl.CmdPixel, func(args []string) (any, error) {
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
			type pixelSnap struct {
				res          ctl.ExplainPixelResult
				sampled      bool
				hasSnapViews bool
			}
			rawSnap, err := s.runOnSurfaceCtl(func() (any, error) {
				res, sampled := s.devExplainPixel(float32(x), float32(y))
				hasViews := len(s.snapshotNativeViewTargets()) > 0
				return pixelSnap{res: res, sampled: sampled, hasSnapViews: hasViews}, nil
			})
			if err != nil {
				return nil, err
			}
			ps := rawSnap.(pixelSnap)
			res := ps.res
			if !ps.sampled || ps.hasSnapViews {
				if rgba, stride, rw, rh, sc, _, _, cerr := s.CaptureRGBA(context.Background(), "software", 0); cerr == nil && len(rgba) > 0 && rw > 0 && rh > 0 {
					px := min(max(int(math.Floor(float64(float32(x)*max(sc, 1)))), 0), rw-1)
					py := min(max(int(math.Floor(float64(float32(y)*max(sc, 1)))), 0), rh-1)
					off := py*max(stride, rw*4) + px*4
					if off+3 < len(rgba) {
						res.RGBA = [4]uint8{rgba[off], rgba[off+1], rgba[off+2], rgba[off+3]}
						res.Hex = fmt.Sprintf("#%02X%02X%02X%02X", res.RGBA[0], res.RGBA[1], res.RGBA[2], res.RGBA[3])
					}
				}
			}
			enrichPixelL2Pick(&res)
			return res, nil
		}),
		ctl.RegisterTargetCommand(s.WindowID, "env", func(args []string) (any, error) {
			return s.handleCtlEnv(args)
		}),
		ctl.RegisterTargetCommand(s.WindowID, "motion", func(args []string) (any, error) {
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
		if s.dev != nil {
			s.dev.mu.Lock()
			runner := s.dev.ctlRunner
			s.dev.mu.Unlock()
			if runner != nil {
				return runner(fn)
			}
		}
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

	totalDur := time.Since(totalStart)
	if totalDur >= 16600*time.Microsecond && d.xray != nil && !d.scrubActive {
		d.xray.Capture(s.FramesRendered, now.Nanoseconds(), s.plan.CullMode, &s.workScene, s.workSceneDevNodes(), &s.plan, time.Now().UnixNano())
	}

	rec.Record(probe.FrameRecord{
		Frame:                   s.FramesRendered,
		Timestamp:               now,
		Total:                   totalDur,
		Phases:                  phases,
		DirtyMask:               dirtyMask,
		Wake:                    wake,
		Flags:                   flags,
		ResidencyTier:           tier,
		Draws:                   s.LastStats.Draws,
		Instances:               s.LastStats.Instances,
		UploadedBytes:           s.LastStats.UploadedBytes,
		DamageRects:             s.LastStats.DamageRects,
		BlurPasses:              s.LastStats.BlurPasses,
		FullDamage:              s.LastStats.FullDamage,
		ItemCount:               uint32(len(s.workScene.Items)),
		ParamCount:              uint32(len(s.workScene.Params)),
		TransformCount:          uint32(len(s.workScene.Transforms)),
		ClipCount:               uint32(len(s.workScene.Clips)),
		ActiveChannels:          uint32(activeCh),
		ActiveInteractiveLeases: uint32(hoverLeases),
		BufferAgeHits:           s.bufferAgeHits,
		CullMode:                uint8(s.plan.CullMode),
		MemorylessDepth:         boolU8(s.plan.Mode == gpu.RDGLowerTBDRMemoryless),
		ScratchRTBytes:          uint64(s.plan.ScratchBytesUsed),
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
		ItemCount:               uint32(len(s.workScene.Items)),
		ParamCount:              uint32(len(s.workScene.Params)),
		TransformCount:          uint32(len(s.workScene.Transforms)),
		ClipCount:               uint32(len(s.workScene.Clips)),
		GlyphRunCount:           glyphRuns,
		ActiveChannels:          activeCh,
		ActiveInteractiveLeases: leases,
		BufferAgeHits:           s.bufferAgeHits,
		CullMode:                uint8(s.plan.CullMode),
		MemorylessDepth:         boolU8(s.plan.Mode == gpu.RDGLowerTBDRMemoryless),
		ScratchRTBytes:          uint64(s.plan.ScratchBytesUsed),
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

func (s *Surface) captureXrayNowCtl(store *XrayStore) (ctl.FrameCaptureSummary, bool, error) {
	if s == nil || store == nil {
		return ctl.FrameCaptureSummary{}, false, nil
	}
	type capOut struct {
		sum ctl.FrameCaptureSummary
		ok  bool
	}
	raw, err := s.runOnSurfaceCtl(func() (any, error) {
		if s.FramesRendered == 0 && len(s.workScene.Items) == 0 && s.width <= 0 {
			return capOut{}, nil
		}
		sum := store.Capture(s.FramesRendered, s.lastStepNow.Nanoseconds(), s.plan.CullMode, &s.workScene, s.workSceneDevNodes(), &s.plan, time.Now().UnixNano())
		return capOut{sum: sum, ok: true}, nil
	})
	if err != nil {
		return ctl.FrameCaptureSummary{}, false, err
	}
	co := raw.(capOut)
	return co.sum, co.ok, nil
}

// SetScrubState freezes presentation on captured frame captureID sliced to
// maxItems/maxSpans (-1 disables either limit) on this non-live Surface.
func (s *Surface) SetScrubState(captureID uint64, maxItems, maxSpans int) error {
	if s == nil || s.dev == nil || s.dev.xray == nil {
		return errors.New("scrub: capture store unavailable")
	}
	var frame XrayFrame
	actualID, ok := s.dev.xray.FrameByID(captureID, &frame)
	if !ok {
		return fmt.Errorf("scrub: capture %d not found", captureID)
	}
	_, err := s.runOnSurfaceCtl(func() (any, error) {
		d := s.ensureDev()
		d.scrubActive = true
		d.scrubID = actualID
		d.scrubMaxItem = maxItems
		d.scrubMaxSpan = maxSpans
		CopyXrayFrame(&d.scrubFrame, &frame)
		SliceSceneForScrub(&d.scrubScene, &d.scrubFrame.Scene, maxItems, maxSpans)
		s.forceRender = true
		s.dirtyRender = true
		if !s.hasConn.Load() {
			_, _, _, _ = s.renderCurrentTimed(false)
		} else {
			s.wakeWithUrgency(true)
		}
		return nil, nil
	})
	return err
}

// ExitScrub exits frame scrub mode and restores normal live Surface rendering.
func (s *Surface) ExitScrub() {
	if s == nil || s.dev == nil {
		return
	}
	_, _ = s.runOnSurfaceCtl(func() (any, error) {
		if s.dev == nil || !s.dev.scrubActive {
			return nil, nil
		}
		s.dev.scrubActive = false
		s.dev.scrubID = 0
		s.dev.scrubMaxItem = -1
		s.dev.scrubMaxSpan = -1
		s.dirty.MarkFull()
		s.workScene.FullPoolDirty = true
		s.workScene.DirtyRects = s.workScene.DirtyRects[:0]
		s.forceRender = true
		s.dirtyRender = true
		if !s.hasConn.Load() {
			_, _, _, _ = s.renderCurrentTimed(false)
		} else {
			s.wakeWithUrgency(true)
		}
		return nil, nil
	})
}

// SurfaceParitySnapshot captures cloned scene/resources on the UI thread so the
// expensive offscreen GPU-vs-software oracle diff runs safely off the UI thread.
type SurfaceParitySnapshot struct {
	Backend    string
	HasFrame   bool
	Scene      scene.GPUScene
	Resources  gpu.Resources
	LiveIssues []string
}

// SnapshotForParityAudit must be called on the Surface's UI thread. Call Run()
// off the UI thread to execute the parity audit and release cloned resources.
func (s *Surface) SnapshotForParityAudit() SurfaceParitySnapshot {
	if s == nil {
		return SurfaceParitySnapshot{Backend: "none"}
	}
	out := SurfaceParitySnapshot{
		Backend: s.backendName(),
	}
	if s.width <= 0 || s.height <= 0 || (s.FramesRendered == 0 && len(s.workScene.Items) == 0) {
		return out
	}
	out.HasFrame = true
	DeepCopyScene(&out.Scene, &s.workScene)
	if out.Scene.LayoutWidth <= 0 {
		out.Scene.LayoutWidth = s.width
	}
	if out.Scene.LayoutHeight <= 0 {
		out.Scene.LayoutHeight = s.height
	}
	if out.Scene.Scale <= 0 {
		out.Scene.Scale = max(s.scale, 1)
	}
	out.LiveIssues = CheckSceneIntegrity(&s.workScene, &s.plan)
	out.Resources = CloneResourcesForOffscreen(s.ResolvedResources())
	return out
}

// Run executes RunSceneParityAudit off the UI thread and releases cloned textures.
func (sp *SurfaceParitySnapshot) Run() ctl.AuditParityResult {
	if sp == nil {
		return ctl.AuditParityResult{OK: false, Note: "empty parity snapshot"}
	}
	if sp.Resources.Textures != nil {
		defer sp.Resources.Textures.Close()
	}
	var sc *scene.GPUScene
	if sp.HasFrame {
		sc = &sp.Scene
	}
	return RunSceneParityAudit(sc, sp.Resources, sp.LiveIssues, sp.Backend, "", ParityCounters{})
}

// DevAuditParity snapshots s on the UI thread and executes the shared scene
// integrity + GPU-vs-software pixel oracle audit off the UI thread.
func (s *Surface) DevAuditParity() ctl.AuditParityResult {
	if s == nil {
		return ctl.AuditParityResult{OK: false, Note: "surface unavailable"}
	}
	raw, err := s.runOnSurfaceCtl(func() (any, error) {
		return s.SnapshotForParityAudit(), nil
	})
	if err != nil {
		return ctl.AuditParityResult{OK: false, Note: err.Error()}
	}
	snap := raw.(SurfaceParitySnapshot)
	return snap.Run()
}

func enrichPixelL2Pick(res *ctl.ExplainPixelResult) {
	if res == nil {
		return
	}
	srv := ctl.Active()
	if srv == nil {
		return
	}
	resp := srv.ExecCommand(fmt.Sprintf("pick %v %v", res.X, res.Y))
	if !resp.OK || len(resp.Data) == 0 {
		return
	}
	var pickObj struct {
		Hit    bool   `json:"hit"`
		NodeID uint64 `json:"node_id"`
		Node   *struct {
			ID     uint64 `json:"id"`
			TestID string `json:"test_id"`
			Label  string `json:"label"`
		} `json:"node"`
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
		if nid != 0 && len(res.L2HitIDs) == 0 {
			res.L2HitIDs = []uint64{nid}
		}
	}
}
