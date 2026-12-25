package rt

import (
	"fmt"
	"math"
	"runtime"
	"runtime/debug"
	"strings"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

const maxIntegrityIssues = 32

func appendIntegrityIssue(issues []string, msg string) []string {
	if len(issues) >= maxIntegrityIssues {
		return issues
	}
	return append(issues, msg)
}

func isFiniteFloat32(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

// CheckSceneIntegrity validates transforms, items, clips, glyphs, spans, and
// layer ops in a materialized GPUScene + RDGPlan.
func CheckSceneIntegrity(sc *scene.GPUScene, plan *gpu.RDGPlan) []string {
	if sc == nil {
		return []string{"nil GPUScene"}
	}
	var issues []string
	nXFs := len(sc.Transforms)
	nClips := len(sc.Clips)
	nGlyphs := len(sc.Glyphs)
	nItems := len(sc.Items)
	nSpans := len(sc.Spans)
	nLayerOps := len(sc.LayerOps)

	for i, xf := range sc.Transforms {
		for row := range 3 {
			for col := range 4 {
				if !isFiniteFloat32(xf.H[row][col]) {
					issues = appendIntegrityIssue(issues, fmt.Sprintf("transform[%d] non-finite H[%d][%d]", i, row, col))
					row = 3
					break
				}
			}
		}
	}

	for i := range sc.Items {
		it := sc.Items[i]
		for j, g := range it.Geom {
			if !isFiniteFloat32(g) {
				issues = appendIntegrityIssue(issues, fmt.Sprintf("item[%d] non-finite geom[%d]", i, j))
				break
			}
		}
		xfIdx, _ := scene.UnpackXFFlags(it.XFFlags)
		if nXFs > 0 && int(xfIdx) >= nXFs {
			issues = appendIntegrityIssue(issues, fmt.Sprintf("item[%d] xf_idx %d >= transforms %d", i, xfIdx, nXFs))
		}
		if it.ClipIdx >= 0 && int(it.ClipIdx) >= nClips {
			issues = appendIntegrityIssue(issues, fmt.Sprintf("item[%d] clip_idx %d >= clips %d", i, it.ClipIdx, nClips))
		}
		if kind, _, _ := scene.UnpackItemKind(it.Kind); kind == scene.KindGlyphRun {
			start := math.Float32bits(it.Param[0])
			cnt := uint32(math.Round(float64(max(it.Param[1], 0))))
			if uint64(start)+uint64(cnt) > uint64(nGlyphs) {
				issues = appendIntegrityIssue(issues, fmt.Sprintf("item[%d] glyph range (%d+%d) exceeds glyphs %d", i, start, cnt, nGlyphs))
			}
		}
	}

	prevNonEmpty := -1
	var prevNonEmptyEnd uint64
	for i, sp := range sc.Spans {
		spEnd := uint64(sp.FirstItem) + uint64(sp.ItemCount)
		if spEnd > uint64(nItems) {
			issues = appendIntegrityIssue(issues, fmt.Sprintf("span[%d] range (%d+%d) exceeds items %d", i, sp.FirstItem, sp.ItemCount, nItems))
		}
		if sp.LayerOpIdx >= 0 && int(sp.LayerOpIdx) >= nLayerOps {
			issues = appendIntegrityIssue(issues, fmt.Sprintf("span[%d] layer_op_idx %d >= layer_ops %d", i, sp.LayerOpIdx, nLayerOps))
		}
		if sp.ItemCount > 0 {
			if prevNonEmpty >= 0 && uint64(sp.FirstItem) < prevNonEmptyEnd {
				issues = appendIntegrityIssue(issues, fmt.Sprintf("span[%d] range [%d,%d) overlaps span[%d] ending at %d", i, sp.FirstItem, spEnd, prevNonEmpty, prevNonEmptyEnd))
			}
			if i+1 < nSpans && sc.Spans[i+1].ItemCount == 0 && sc.Spans[i+1].FirstItem > 0 && spEnd > uint64(sc.Spans[i+1].FirstItem) {
				issues = appendIntegrityIssue(issues, fmt.Sprintf("span[%d] range [%d,%d) overlaps span[%d] first_item %d", i, sp.FirstItem, spEnd, i+1, sc.Spans[i+1].FirstItem))
			}
			prevNonEmpty = i
			prevNonEmptyEnd = spEnd
		}
	}
	if plan != nil {
		for i, p := range plan.Passes {
			if p.Kind == gpu.RDGPassMainRender && uint64(p.SpanStart)+uint64(p.SpanCount) > uint64(nSpans) && nSpans > 0 {
				issues = appendIntegrityIssue(issues, fmt.Sprintf("pass[%d] span range (%d+%d) exceeds spans %d", i, p.SpanStart, p.SpanCount, nSpans))
			}
			if p.TargetIdx >= 0 && int(p.TargetIdx) >= len(plan.Targets) {
				issues = appendIntegrityIssue(issues, fmt.Sprintf("pass[%d] target_idx %d >= targets %d", i, p.TargetIdx, len(plan.Targets)))
			}
		}
	}
	return issues
}

// ResolveParityBackendName selects the canonical GPU/software backend name for
// scene parity oracle comparison.
func ResolveParityBackendName(resolved, pref string) string {
	switch strings.ToLower(strings.TrimSpace(resolved)) {
	case "metal", "vulkan", "d3d12", "software":
		return strings.ToLower(strings.TrimSpace(resolved))
	}
	switch strings.ToLower(strings.TrimSpace(pref)) {
	case "metal", "vulkan", "d3d12", "software":
		return strings.ToLower(strings.TrimSpace(pref))
	case "vk":
		return "vulkan"
	case "sw":
		return "software"
	}
	switch runtime.GOOS {
	case "windows":
		return "d3d12"
	case "linux":
		return "vulkan"
	default:
		return "metal"
	}
}

// ParityCounters carries optional host/surface delivery counters included in
// ctl.AuditParityResult.
type ParityCounters struct {
	UnrenderedOverwrites uint64
	DrawableDeferrals    uint64
	RenderErrors         uint64
}

// RunSceneParityAudit checks scene integrity and, when a hardware GPU backend
// is active, renders sc offscreen on both targetBackend and the software oracle
// to compute pixel-level max delta and mismatch stats. Shared by non-live
// Surface and --live devhost Host.
func RunSceneParityAudit(sc *scene.GPUScene, res gpu.Resources, liveIssues []string, resolvedBackend, gpuPref string, counters ParityCounters) ctl.AuditParityResult {
	pref := strings.ToLower(strings.TrimSpace(gpuPref))
	targetBackend := ResolveParityBackendName(resolvedBackend, pref)
	out := ctl.AuditParityResult{
		Backend:              targetBackend,
		UnrenderedOverwrites: counters.UnrenderedOverwrites,
		DrawableDeferrals:    counters.DrawableDeferrals,
		RenderErrors:         counters.RenderErrors,
	}
	if sc == nil || sc.LayoutWidth <= 0 || sc.LayoutHeight <= 0 {
		out.Note = "no rendered frame available"
		out.OK = counters.UnrenderedOverwrites == 0 && counters.RenderErrors == 0
		return out
	}

	scale := sc.Scale
	if scale <= 0 {
		scale = 1
	}
	pw := max(int(math.Ceil(float64(sc.LayoutWidth*scale))), 1)
	ph := max(int(math.Ceil(float64(sc.LayoutHeight*scale))), 1)
	out.Viewport = [2]int{pw, ph}
	out.Scale = scale
	out.IntegrityIssues = append(out.IntegrityIssues, liveIssues...)

	if pref == "software" || pref == "sw" || targetBackend == "software" {
		out.Backend = "software"
		out.Note = "software backend active; pixel oracle diff skipped"
		out.OK = len(out.IntegrityIssues) == 0 && counters.UnrenderedOverwrites == 0 && counters.RenderErrors == 0
		return out
	}

	defer func() {
		runtime.GC()
		debug.FreeOSMemory()
	}()

	mr, err := NewOffscreenRenderer(targetBackend, pw, ph, scale)
	if err != nil {
		out.Note = fmt.Sprintf("%s offscreen unavailable (%v); integrity only", targetBackend, err)
		out.OK = len(out.IntegrityIssues) == 0 && counters.UnrenderedOverwrites == 0 && counters.RenderErrors == 0
		return out
	}
	defer mr.Destroy()
	if got := GPUBackendName(mr.Caps().Backend); got != "" && got != "unknown" {
		out.Backend = got
	}

	sr, err := NewOffscreenRenderer("software", pw, ph, scale)
	if err != nil {
		out.Note = fmt.Sprintf("software oracle unavailable (%v); integrity only", err)
		out.OK = len(out.IntegrityIssues) == 0 && counters.UnrenderedOverwrites == 0 && counters.RenderErrors == 0
		return out
	}
	defer sr.Destroy()

	vp := geom.RectF{W: float64(sc.LayoutWidth), H: float64(sc.LayoutHeight)}
	var rdg gpu.RDGCompiler
	var mPlan, sPlan gpu.RDGPlan
	sc.DirtyRects = sc.DirtyRects[:0]
	sc.FullPoolDirty = true
	rdg.Compile(sc, mr.Caps(), scene.CullCPU, vp, &mPlan)
	rdg.Compile(sc, sr.Caps(), scene.CullCPU, vp, &sPlan)
	for _, msg := range CheckSceneIntegrity(sc, &mPlan) {
		out.IntegrityIssues = appendIntegrityIssue(out.IntegrityIssues, msg)
	}

	if _, err := mr.Render(sc, &mPlan, res); err != nil {
		out.Note = fmt.Sprintf("%s render failed: %v", out.Backend, err)
		out.OK = false
		return out
	}
	_ = mr.Present()
	if _, err := sr.Render(sc, &sPlan, res); err != nil {
		out.Note = fmt.Sprintf("software oracle render failed: %v", err)
		out.OK = false
		return out
	}

	mPix := make([]byte, pw*ph*4)
	sPix := make([]byte, pw*ph*4)
	var mStride, mw, mh int
	var mOK bool
	if mRR, ok := mr.(gpu.ReadbackRenderer); ok {
		mStride, mw, mh, mOK = mRR.Readback(mPix)
	}
	var sStride, sw, sh int
	var sOK bool
	if sRR, ok := sr.(gpu.ReadbackRenderer); ok {
		sStride, sw, sh, sOK = sRR.Readback(sPix)
	}
	if !mOK || !sOK || mw != sw || mh != sh {
		out.Note = "offscreen readback unavailable"
		out.OK = len(out.IntegrityIssues) == 0 && counters.UnrenderedOverwrites == 0 && counters.RenderErrors == 0
		return out
	}

	maxDelta, mismatches, firstX, firstY := 0, 0, 0, 0
	var gotFirst, wantFirst [4]uint8
	for y := range mh {
		mRow := mPix[y*mStride:]
		sRow := sPix[y*sStride:]
		for x := range mw {
			o := x * 4
			md := max(
				absIntDiff(int(mRow[o]), int(sRow[o])),
				absIntDiff(int(mRow[o+1]), int(sRow[o+1])),
				absIntDiff(int(mRow[o+2]), int(sRow[o+2])),
				absIntDiff(int(mRow[o+3]), int(sRow[o+3])),
			)
			if md > maxDelta {
				maxDelta = md
			}
			if md > 3 {
				if mismatches == 0 {
					firstX, firstY = x, y
					gotFirst = [4]uint8{mRow[o], mRow[o+1], mRow[o+2], mRow[o+3]}
					wantFirst = [4]uint8{sRow[o], sRow[o+1], sRow[o+2], sRow[o+3]}
				}
				mismatches++
			}
		}
	}

	total := mw * mh
	out.PixelChecked = true
	out.MaxDelta = maxDelta
	out.MismatchPixels = mismatches
	out.TotalPixels = total
	if total > 0 {
		out.MismatchPct = float64(mismatches) * 100.0 / float64(total)
	}
	if mismatches > 0 {
		out.FirstMismatchXY = [2]int{firstX, firstY}
		out.GotRGBA = gotFirst
		out.WantRGBA = wantFirst
	}
	out.OK = len(out.IntegrityIssues) == 0 && maxDelta <= 3 && out.MismatchPct <= 0.5 && counters.UnrenderedOverwrites == 0 && counters.RenderErrors == 0
	return out
}

func absIntDiff(a, b int) int {
	if a >= b {
		return a - b
	}
	return b - a
}
