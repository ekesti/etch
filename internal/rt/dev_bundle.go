package rt

import (
	"fmt"
	"math"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/probe"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

// DevL1Bundle returns a live read-only inspection bundle of Surface, Pacer,
// ChannelBank, SceneStore, Hit Router, and Probe telemetry.
func (s *Surface) DevL1Bundle() ctl.L1Bundle {
	var bundle ctl.L1Bundle
	if s == nil {
		return bundle
	}
	now := s.now()
	resStats := s.residency.Stats(now)
	s.pacerMu.Lock()
	pacerStats := s.pacer.Stats()
	s.pacerMu.Unlock()

	var dirtyBits []string
	var lastWake string
	var areaFrac float32
	if s.dev != nil {
		s.dev.mu.Lock()
		areaFrac = s.dev.lastAreaFrac
		lastWake = s.dev.lastWake.String()
		dm := s.dev.lastDirty
		s.dev.mu.Unlock()
		if dm&(1<<0) != 0 {
			dirtyBits = append(dirtyBits, "motion")
		}
		if dm&(1<<1) != 0 {
			dirtyBits = append(dirtyBits, "commit")
		}
		if dm&(1<<2) != 0 {
			dirtyBits = append(dirtyBits, "full_damage")
		}
	}
	if s.dirtyRender {
		dirtyBits = append(dirtyBits, "pending_render")
	}

	var focused bool
	if s.hasConn.Load() {
		focused = resStats.Focused
	}
	axNodes := 0
	if tr := s.access.SnapshotTree(); tr != nil {
		axNodes = len(tr.Nodes)
	}

	bundle.Surface = ctl.L1SurfaceInfo{
		Viewport:        [2]int{physPixels(s.width, s.scale), physPixels(s.height, s.scale)},
		DIPViewport:     ctl.Rect{W: s.width, H: s.height},
		Scale:           s.scale,
		Visible:         !resStats.Hidden,
		Focused:         focused,
		AccessOn:        s.accessActive.Load(),
		AXNodeCount:     axNodes,
		ResidencyTier:   residencyTierName(resStats.Tier),
		ResidencyIdleNS: resStats.IdleDuration.Nanoseconds(),
		ResidencyNextNS: resStats.NextCheck.Nanoseconds(),
		DirtyBits:       dirtyBits,
		LastWakeReason:  lastWake,
		FrameSeq:        s.FramesRendered,
	}
	bundle.Pacer = ctl.L1PacerInfo{
		RefreshNS:      pacerStats.RefreshNS,
		TargetHz:       pacerStats.TargetHz,
		P95NS:          pacerStats.P95NS,
		SafetyMarginNS: pacerStats.SafetyMarginNS,
		MotionActive:   pacerStats.MotionActive,
		Uncapped:       pacerStats.Uncapped,
		Frames:         max(pacerStats.Frames, s.FramesRendered),
		ColdWakes:      pacerStats.ColdWakes,
	}
	bundle.Channels = s.bank.inspectTracks()
	if s.hitIdx != nil {
		bundle.Hit.RegionCount = s.hitIdx.Len()
	}
	if s.router != nil {
		bundle.Hit.Hovered = s.router.Hovered()
		bundle.Hit.HoveredChain = s.router.HoveredChain(nil)
		bundle.Hit.Pressed = s.router.Pressed()
		bundle.Hit.Captured = s.router.Captured()
		bundle.Hit.Focused = s.router.Focused()
	}
	bundle.Hit.Cursor = cursorName(s.cursor)
	bundle.SceneStore = s.sceneStoreStats()
	bundle.DirtyAreaFrac = areaFrac

	rec := probe.Default()
	if rec != nil {
		sum := rec.Summary()
		attrs := rec.RecentAttributionsSince(nil, 0)
		var scopeAttr []ctl.L1ScopeAttribution
		for i := max(len(attrs)-16, 0); i < len(attrs); i++ {
			a := attrs[i]
			scopeAttr = append(scopeAttr, ctl.L1ScopeAttribution{
				Seq:     a.Seq,
				Frame:   a.Frame,
				ScopeID: a.ScopeID,
				Reason:  attributionReasonName(a.Reason),
			})
		}
		bundle.Probe = ctl.L1ProbeInfo{
			Enabled:      rec.Enabled(),
			Mask:         uint32(rec.Mask()),
			TotalFrames:  max(sum.TotalFrames, s.FramesRendered),
			Wakeups:      sum.Wakeups,
			RootRebuilds: sum.RootRebuilds,
			JankCount:    sum.JankCount,
			TotalP50NS:   sum.TotalP50.Nanoseconds(),
			TotalP95NS:   sum.TotalP95.Nanoseconds(),
			TotalMaxNS:   sum.TotalMax.Nanoseconds(),
			WakeInput:    sum.WakeHist[probe.WakeInput],
			WakeMotion:   sum.WakeHist[probe.WakeMotion],
			WakeDirty:    sum.WakeHist[probe.WakeDirty],
			WakeEnv:      sum.WakeHist[probe.WakeEnv],
			WakeResize:   sum.WakeHist[probe.WakeResize],
			WakeExplicit: sum.WakeHist[probe.WakeExplicit],
			Attributions: scopeAttr,
		}
		for _, r := range tailRecentInputs(rec, 16) {
			bundle.Hit.RecentInput = append(bundle.Hit.RecentInput, ctl.InputEventRecord{
				Seq:          r.Seq,
				TimestampNS:  r.Timestamp.Nanoseconds(),
				X:            r.X,
				Y:            r.Y,
				TargetNodeID: r.HitNodeID,
			})
		}
	}
	tel := s.collectTelemetry()
	bundle.Telemetry = &tel
	return bundle
}

func (s *Surface) now() time.Duration {
	return time.Since(startMonotonicTime)
}

var startMonotonicTime = time.Now()

func tailRecentInputs(rec *probe.Recorder, limit int) []probe.InputRecord {
	if rec == nil {
		return nil
	}
	in := rec.RecentInputs(nil, 0)
	if limit > 0 && len(in) > limit {
		in = in[len(in)-limit:]
	}
	return in
}

func lookupName[T ~uint8 | ~uint32](names []string, v T, fallback string) string {
	if int(v) < len(names) && names[v] != "" {
		return names[v]
	}
	return fallback
}

var cursorNames = [...]string{
	input.CursorDefault:    "default",
	input.CursorPointer:    "pointer",
	input.CursorText:       "text",
	input.CursorMove:       "move",
	input.CursorResizeEW:   "ew-resize",
	input.CursorResizeNS:   "ns-resize",
	input.CursorResizeNWSE: "nwse-resize",
	input.CursorResizeNESW: "nesw-resize",
	input.CursorNotAllowed: "not-allowed",
	input.CursorCrosshair:  "crosshair",
	input.CursorGrab:       "grab",
	input.CursorGrabbing:   "grabbing",
}

func cursorName(c input.Cursor) string {
	return lookupName(cursorNames[:], c, "custom")
}

var residencyTierNames = [...]string{
	gpu.ResidencyActive:    "active",
	gpu.ResidencyTier1A:    "tier1a",
	gpu.ResidencyTier1B:    "tier1b",
	gpu.ResidencyHidden:    "hidden",
	gpu.ResidencyLowMemory: "low_memory",
}

func residencyTierName(t gpu.ResidencyTier) string {
	return lookupName(residencyTierNames[:], t, "unknown")
}

var attributionReasonNames = [...]string{
	probe.ReasonDirtyScope:      "dirty_scope",
	probe.ReasonEnvChange:       "env",
	probe.ReasonStateMutation:   "state",
	probe.ReasonStructuralWatch: "watch",
	probe.ReasonRootFallback:    "root",
}

func attributionReasonName(r probe.AttributionReason) string {
	return lookupName(attributionReasonNames[:], r, "unknown")
}

var rdgPassKindNames = [...]string{
	gpu.RDGPassGPUCull:        "gpu_cull",
	gpu.RDGPassMainRender:     "main_render",
	gpu.RDGPassLayerPush:      "layer_push",
	gpu.RDGPassLayerPop:       "layer_pop",
	gpu.RDGPassScratchGroup:   "scratch_group",
	gpu.RDGPassComputeROIBlur: "compute_roi_blur",
	gpu.RDGPassExport:         "export",
}

func rdgPassKindName(k gpu.RDGPassKind) string {
	return lookupName(rdgPassKindNames[:], k, "unknown")
}

var itemKindNames = [...]string{
	scene.KindRect:     "rect",
	scene.KindGradient: "gradient",
	scene.KindShadow:   "shadow",
	scene.KindGlyph:    "glyph",
	scene.KindBezier:   "bezier",
	scene.KindGlyphRun: "glyph_run",
	scene.KindCurve:    "curve",
	scene.KindImage:    "image",
	scene.KindCustom:   "custom",
	scene.KindBackdrop: "backdrop",
}

func itemKindName(k scene.ItemKind) string {
	return lookupName(itemKindNames[:], k, "unknown")
}

// DevXrayBundle returns live GPU Scene pool, RDG pass list, and ChannelBank diagnostics.
func (s *Surface) DevXrayBundle() ctl.XrayBundle {
	if s == nil {
		return ctl.XrayBundle{}
	}
	cullStr := "cpu_drawlist"
	if s.plan.CullMode == scene.CullGPU {
		cullStr = "gpu_cull"
	}
	rdgMode := "imr_l2_scratch"
	if s.plan.Mode == gpu.RDGLowerTBDRMemoryless {
		rdgMode = "tbdr_memoryless"
	}
	passes := make([]ctl.RDGPassSummary, 0, len(s.plan.Passes))
	for i, p := range s.plan.Passes {
		ps := ctl.RDGPassSummary{
			Index:     i,
			Kind:      rdgPassKindName(p.Kind),
			SpanStart: p.SpanStart,
			SpanCount: p.SpanCount,
		}
		if p.TargetIdx >= 0 && int(p.TargetIdx) < len(s.plan.Targets) {
			t := s.plan.Targets[p.TargetIdx]
			ps.TargetW = t.Width
			ps.TargetH = t.Height
			ps.Memoryless = t.Memoryless
		}
		passes = append(passes, ps)
	}
	var areaFrac float32
	if s.dev != nil {
		s.dev.mu.Lock()
		areaFrac = s.dev.lastAreaFrac
		s.dev.mu.Unlock()
	}
	xb := ctl.XrayBundle{
		Backend:    s.backendName(),
		Surfaces:   1,
		CullMode:   cullStr,
		RDGMode:    rdgMode,
		DirtyArea:  areaFrac,
		Passes:     passes,
		SceneStore: s.sceneStoreStats(),
		Atlas:      SnapshotAtlasStats(s.ResolvedResources()),
		Telemetry:  s.collectTelemetry(),
		Channels:   s.bank.inspectTracks(),
	}
	if rec := probe.Default(); rec != nil {
		for _, r := range tailRecentInputs(rec, 16) {
			xb.RecentInputs = append(xb.RecentInputs, ctl.InputEventRecord{
				Seq:          r.Seq,
				TimestampNS:  r.Timestamp.Nanoseconds(),
				X:            r.X,
				Y:            r.Y,
				TargetNodeID: r.HitNodeID,
			})
		}
		attrs := rec.RecentAttributionsSince(nil, 0)
		for i := max(len(attrs)-16, 0); i < len(attrs); i++ {
			a := attrs[i]
			out := ctl.ScopeAttributionOut{
				Seq:     a.Seq,
				Frame:   a.Frame,
				ScopeID: a.ScopeID,
				Reason:  a.Reason,
			}
			if meta, ok := ctl.LookupScopeMeta(a.ScopeID); ok {
				out.Label, out.Callsite, out.Trigger = meta.Label, meta.Callsite, meta.Trigger
			}
			xb.RecentScopes = append(xb.RecentScopes, out)
		}
	}
	return xb
}

// DevExplainPixel returns the GPUScene primitive stack and sampled RGBA pixel at surface DIP (x, y).
func (s *Surface) DevExplainPixel(x, y float32) ctl.ExplainPixelResult {
	res, _ := s.devExplainPixel(x, y)
	return res
}

func (s *Surface) devExplainPixel(x, y float32) (ctl.ExplainPixelResult, bool) {
	res := ctl.ExplainPixelResult{X: x, Y: y, Hex: "#00000000"}
	if s == nil {
		return res, false
	}
	sampled := false
	// Sample pixel if backend supports CPU readback.
	s.rendererMu.Lock()
	if _, ok := s.renderer.(gpu.ReadbackRenderer); ok && s.width > 0 && s.height > 0 {
		sc := max(s.scale, 1)
		pw, ph := physPixels(s.width, sc), physPixels(s.height, sc)
		var pix []byte
		rw, rh, buf := gpu.ReadbackPixels(s.renderer, pw, ph, &pix)
		if len(buf) > 0 && rw > 0 && rh > 0 {
			px := min(max(int(math.Floor(float64(x*sc))), 0), rw-1)
			py := min(max(int(math.Floor(float64(y*sc))), 0), rh-1)
			off := (py*rw + px) * 4
			if off+3 < len(buf) {
				res.RGBA = [4]uint8{buf[off], buf[off+1], buf[off+2], buf[off+3]}
				res.Hex = fmt.Sprintf("#%02X%02X%02X%02X", res.RGBA[0], res.RGBA[1], res.RGBA[2], res.RGBA[3])
				sampled = true
			}
		}
	}
	s.rendererMu.Unlock()
	// Build GPUScene primitive stack at (x, y) back-to-front.
	itemToNode := s.workSceneDevNodes()
	for i, it := range s.workScene.Items {
		xfIdx, _ := scene.UnpackXFFlags(it.XFFlags)
		lx, ly := x, y
		if int(xfIdx) < len(s.workScene.Transforms) {
			t := s.workScene.Transforms[xfIdx]
			if t.FrontFacing == 0 {
				continue
			}
			var ok bool
			if lx, ly, ok = scene.UnprojectPoint(t, x, y); !ok {
				continue
			}
		}
		if it.Geom[2] <= 0 || it.Geom[3] <= 0 || lx < it.Geom[0] || lx > it.Geom[0]+it.Geom[2] || ly < it.Geom[1] || ly > it.Geom[1]+it.Geom[3] {
			continue
		}
		if !scenePointInClip(&s.workScene, it.ClipIdx, x, y) {
			continue
		}
		k, _, _ := scene.UnpackItemKind(it.Kind)
		var nid uint64
		if i < len(itemToNode) {
			nid = itemToNode[i]
		}
		res.Primitives = append(res.Primitives, ctl.PixelPrimHit{
			Index:     i,
			Kind:      itemKindName(k),
			NodeID:    nid,
			Transform: xfIdx,
			Bounds:    ctl.Rect{X: it.Geom[0], Y: it.Geom[1], W: it.Geom[2], H: it.Geom[3]},
			Opacity:   it.Color0[3],
		})
	}
	if s.hitIdx != nil {
		vp := geom.RectF{W: float64(s.width), H: float64(s.height)}
		hits := s.hitIdx.HitTest(float64(x), float64(y), s.workScene.Transforms, s.workScene.Clips, vp, nil)
		for _, h := range hits {
			res.L2HitIDs = append(res.L2HitIDs, h.NodeID)
		}
	}
	return res, sampled
}

func (s *Surface) workSceneDevNodes() []uint64 {
	if s == nil {
		return nil
	}
	var out []uint64
	for _, sid := range s.store.order {
		seg := s.store.byID[sid]
		if seg == nil {
			continue
		}
		if len(seg.DevItemToNode) == len(seg.Items) {
			out = append(out, seg.DevItemToNode...)
		} else {
			for range seg.Items {
				out = append(out, 0)
			}
		}
	}
	return out
}

func scenePointInClip(sc *scene.GPUScene, clipIdx int32, wx, wy float32) bool {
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
