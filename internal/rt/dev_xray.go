package rt

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/atlas"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/rt/probe/ctl"
)

// XrayRingCap is the bounded ring buffer capacity for captured L0 frames shared
// between non-live Surface DevTools and --live devhost Host.
const XrayRingCap = 12

// XrayFrame holds a deep-copied L0 GPUScene plus metadata for frame scrubbing,
// pass dumps, and jank correlation.
type XrayFrame struct {
	FrameSeq          uint64
	ClientTimestampNS int64
	CullMode          scene.CullMode
	Scene             scene.GPUScene
	DevItemToNode     []uint64
}

// Reset clears f while retaining slice capacity.
func (f *XrayFrame) Reset() {
	if f == nil {
		return
	}
	f.FrameSeq = 0
	f.ClientTimestampNS = 0
	f.CullMode = 0
	f.Scene.Reset()
	f.DevItemToNode = f.DevItemToNode[:0]
}

// CopyXrayFrame deep-copies src into dst.
func CopyXrayFrame(dst, src *XrayFrame) {
	if dst == nil {
		return
	}
	if src == nil {
		dst.Reset()
		return
	}
	dst.FrameSeq = src.FrameSeq
	dst.ClientTimestampNS = src.ClientTimestampNS
	dst.CullMode = src.CullMode
	DeepCopyScene(&dst.Scene, &src.Scene)
	dst.DevItemToNode = append(dst.DevItemToNode[:0], src.DevItemToNode...)
}

type xrayCapture struct {
	id      uint64
	tsNS    int64
	summary ctl.FrameCaptureSummary
	frame   XrayFrame
	plan    gpu.RDGPlan
}

// XrayStore keeps a bounded ring buffer of captured L0 GPUScene + RDGPlan
// frames for zero-overhead on-demand inspection and scrubbing.
type XrayStore struct {
	armed       atomic.Bool
	userCleared atomic.Bool

	mu     sync.RWMutex
	nextID uint64
	ring   [XrayRingCap]xrayCapture
	head   int
	count  int
}

// NewXrayStore allocates a bounded frame-capture ring store.
func NewXrayStore() *XrayStore { return &XrayStore{} }

// ArmCapture requests capture of the next rendered frame.
func (x *XrayStore) ArmCapture() {
	if x == nil {
		return
	}
	x.userCleared.Store(false)
	x.armed.Store(true)
}

// Armed reports whether the next rendered frame should be captured.
func (x *XrayStore) Armed() bool {
	return x != nil && x.armed.Load()
}

// UserCleared reports whether the user explicitly cleared captures and no new
// capture has been recorded or armed since.
func (x *XrayStore) UserCleared() bool {
	if x == nil {
		return false
	}
	return x.userCleared.Load()
}

// MaybeCapture records a frame only when Armed (single atomic check on the hot
// render path -> 0 allocations when unarmed).
func (x *XrayStore) MaybeCapture(frameSeq uint64, clientTSNS int64, cull scene.CullMode, sc *scene.GPUScene, devItemToNode []uint64, plan *gpu.RDGPlan, tsNS int64) bool {
	if x == nil || sc == nil || !x.armed.Load() {
		return false
	}
	if !x.armed.Swap(false) {
		return false
	}
	x.Capture(frameSeq, clientTSNS, cull, sc, devItemToNode, plan, tsNS)
	return true
}

// Capture records a deep copy of sc + plan into the bounded ring buffer.
func (x *XrayStore) Capture(frameSeq uint64, clientTSNS int64, cull scene.CullMode, sc *scene.GPUScene, devItemToNode []uint64, plan *gpu.RDGPlan, tsNS int64) ctl.FrameCaptureSummary {
	if x == nil {
		return ctl.FrameCaptureSummary{}
	}
	x.userCleared.Store(false)
	x.mu.Lock()
	defer x.mu.Unlock()

	x.nextID++
	id := x.nextID
	slot := &x.ring[x.head]
	slot.id = id
	slot.tsNS = tsNS
	slot.frame.FrameSeq = frameSeq
	slot.frame.ClientTimestampNS = clientTSNS
	slot.frame.CullMode = cull
	DeepCopyScene(&slot.frame.Scene, sc)
	slot.frame.DevItemToNode = append(slot.frame.DevItemToNode[:0], devItemToNode...)
	CopyRDGPlan(&slot.plan, plan)
	slot.summary = BuildCaptureSummary(id, tsNS, frameSeq, clientTSNS, &slot.frame.Scene, &slot.plan)

	x.head = (x.head + 1) % XrayRingCap
	if x.count < XrayRingCap {
		x.count++
	}
	return slot.summary
}

// Last returns the most recently captured frame summary.
func (x *XrayStore) Last() (ctl.FrameCaptureSummary, bool) {
	if x == nil {
		return ctl.FrameCaptureSummary{}, false
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.count == 0 {
		return ctl.FrameCaptureSummary{}, false
	}
	idx := (x.head - 1 + XrayRingCap) % XrayRingCap
	return x.ring[idx].summary, true
}

// List returns all captured frame summaries ordered oldest to newest.
func (x *XrayStore) List() []ctl.FrameCaptureSummary {
	if x == nil {
		return nil
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.count == 0 {
		return []ctl.FrameCaptureSummary{}
	}
	out := make([]ctl.FrameCaptureSummary, 0, x.count)
	start := (x.head - x.count + XrayRingCap) % XrayRingCap
	for i := 0; i < x.count; i++ {
		idx := (start + i) % XrayRingCap
		out = append(out, x.ring[idx].summary)
	}
	return out
}

// Clear empties all recorded captures and marks the store user-cleared so auto
// initial capture does not immediately refill it.
func (x *XrayStore) Clear() {
	if x == nil {
		return
	}
	x.userCleared.Store(true)
	x.armed.Store(false)
	x.mu.Lock()
	x.head = 0
	x.count = 0
	for i := range x.ring {
		x.ring[i].id = 0
		x.ring[i].summary = ctl.FrameCaptureSummary{}
		x.ring[i].frame.Reset()
		x.ring[i].plan.Reset()
	}
	x.mu.Unlock()
}

// ResetForReload clears stale captures across a hot reload while allowing auto
// initial capture again.
func (x *XrayStore) ResetForReload() {
	if x == nil {
		return
	}
	x.Clear()
	x.userCleared.Store(false)
}

func (x *XrayStore) findSlotLocked(id uint64) (*xrayCapture, bool) {
	if x.count == 0 {
		return nil, false
	}
	if id == 0 {
		return &x.ring[(x.head-1+XrayRingCap)%XrayRingCap], true
	}
	start := (x.head - x.count + XrayRingCap) % XrayRingCap
	for i := 0; i < x.count; i++ {
		idx := (start + i) % XrayRingCap
		if x.ring[idx].id == id {
			return &x.ring[idx], true
		}
	}
	return nil, false
}

// DumpByID builds a detailed span/pass/item dump for capture id (or latest when id == 0).
func (x *XrayStore) DumpByID(id uint64) (ctl.FrameCaptureDump, bool) {
	if x == nil {
		return ctl.FrameCaptureDump{}, false
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	slot, ok := x.findSlotLocked(id)
	if !ok {
		return ctl.FrameCaptureDump{}, false
	}
	return BuildCaptureDump(slot.summary, &slot.frame.Scene, slot.frame.DevItemToNode, &slot.plan), true
}

// FrameByID copies capture id (or latest when id == 0) into dst and returns its actual ID.
func (x *XrayStore) FrameByID(id uint64, dst *XrayFrame) (uint64, bool) {
	if x == nil || dst == nil {
		return 0, false
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	slot, ok := x.findSlotLocked(id)
	if !ok {
		return 0, false
	}
	CopyXrayFrame(dst, &slot.frame)
	return slot.id, true
}

// LatestFrame copies the most recent captured frame into dst.
func (x *XrayStore) LatestFrame(dst *XrayFrame) bool {
	if x == nil || dst == nil {
		return false
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.count == 0 {
		return false
	}
	idx := (x.head - 1 + XrayRingCap) % XrayRingCap
	CopyXrayFrame(dst, &x.ring[idx].frame)
	return true
}

// CopyRDGPlan copies src into dst without aliasing Targets or Passes slices.
func CopyRDGPlan(dst, src *gpu.RDGPlan) {
	if dst == nil {
		return
	}
	if src == nil {
		dst.Reset()
		return
	}
	dst.Mode = src.Mode
	dst.CullMode = src.CullMode
	dst.ScratchBytesUsed = src.ScratchBytesUsed
	dst.Targets = append(dst.Targets[:0], src.Targets...)
	dst.Passes = append(dst.Passes[:0], src.Passes...)
}

// SliceSceneForScrub produces a shallow scrubbed view of src truncated to
// maxItems and/or maxSpans (-1 disables either limit) with FullPoolDirty=true
// and DirtyRects=nil so the renderer paints the exact sliced prefix cleanly.
func SliceSceneForScrub(dst, src *scene.GPUScene, maxItems, maxSpans int) {
	if dst == nil || src == nil {
		return
	}
	*dst = *src
	if maxItems >= 0 && maxItems < len(src.Items) {
		dst.Items = src.Items[:maxItems]
		if maxItems < len(src.Bounds) {
			dst.Bounds = src.Bounds[:maxItems]
		}
		n := uint32(maxItems)
		clipped := make([]scene.SpanDesc, 0, len(src.Spans))
		for i, sp := range src.Spans {
			if maxSpans >= 0 && i >= maxSpans {
				break
			}
			if sp.FirstItem >= n {
				break
			}
			if sp.FirstItem+sp.ItemCount > n {
				sp.ItemCount = n - sp.FirstItem
			}
			clipped = append(clipped, sp)
		}
		dst.Spans = clipped
	} else if maxSpans >= 0 && maxSpans < len(src.Spans) {
		dst.Spans = src.Spans[:maxSpans]
		if maxSpans == 0 {
			dst.Items = src.Items[:0]
			dst.Bounds = src.Bounds[:0]
		} else {
			last := src.Spans[maxSpans-1]
			end := min(int(last.FirstItem+last.ItemCount), len(src.Items))
			dst.Items = src.Items[:end]
			if end < len(src.Bounds) {
				dst.Bounds = src.Bounds[:end]
			}
		}
	}
	dst.DirtyRects = nil
	dst.FullPoolDirty = true
}

// BuildCaptureSummary constructs a ctl.FrameCaptureSummary from a GPUScene and RDGPlan.
func BuildCaptureSummary(id uint64, tsNS int64, frameSeq uint64, clientTSNS int64, sc *scene.GPUScene, plan *gpu.RDGPlan) ctl.FrameCaptureSummary {
	sum := ctl.FrameCaptureSummary{
		CaptureID:         id,
		FrameSeq:          frameSeq,
		TimestampNS:       tsNS,
		ClientTimestampNS: clientTSNS,
	}
	if sc == nil {
		return sum
	}
	scale := sc.Scale
	if scale <= 0 {
		scale = 1
	}
	sum.Viewport = [2]int{int(sc.LayoutWidth + 0.5), int(sc.LayoutHeight + 0.5)}
	sum.Scale = scale
	sum.ItemCount = len(sc.Items)
	sum.ParamCount = len(sc.Params)
	sum.TransformCount = len(sc.Transforms)
	sum.ClipCount = len(sc.Clips)
	sum.GlyphCount = len(sc.Glyphs)
	sum.LayerOpCount = len(sc.LayerOps)
	sum.SpanCount = len(sc.Spans)
	sum.DamageRects = len(sc.DirtyRects)
	sum.FullDamage = len(sc.DirtyRects) == 0
	for i := range sc.Spans {
		if sc.Spans[i].DepthBiasPassA {
			sum.EarlyZPrims += int(sc.Spans[i].ItemCount)
		}
	}
	if plan != nil {
		sum.PassCount = len(plan.Passes)
		sum.ScratchRTBytes = uint64(plan.ScratchBytesUsed)
		if plan.CullMode == scene.CullGPU {
			sum.CullMode = "gpu"
		} else {
			sum.CullMode = "cpu"
		}
		if plan.Mode == gpu.RDGLowerIMRL2Scratch {
			sum.RDGMode = "imr_l2_scratch"
		} else {
			sum.RDGMode = "tbdr_memoryless"
		}
		if sc.LayoutWidth > 0 && sc.LayoutHeight > 0 && len(sc.DirtyRects) > 0 {
			var area float64
			for _, dr := range sc.DirtyRects {
				if dr.W > 0 && dr.H > 0 {
					area += dr.W * dr.H
				}
			}
			sum.DirtyAreaFrac = float32(area / float64(sc.LayoutWidth*sc.LayoutHeight))
		}
	}
	return sum
}

// BuildCaptureDump builds the full span/pass/item breakdown for a captured frame.
func BuildCaptureDump(sum ctl.FrameCaptureSummary, sc *scene.GPUScene, devItemToNode []uint64, plan *gpu.RDGPlan) ctl.FrameCaptureDump {
	out := ctl.FrameCaptureDump{Summary: sum}
	if sc == nil {
		return out
	}
	for i, sp := range sc.Spans {
		out.Spans = append(out.Spans, ctl.FrameCaptureSpan{
			Index:          i,
			LayerOpIdx:     sp.LayerOpIdx,
			FirstItem:      sp.FirstItem,
			ItemCount:      sp.ItemCount,
			DepthBiasPassA: sp.DepthBiasPassA,
			Bounds:         ctl.Rect{X: float32(sp.Bounds.X), Y: float32(sp.Bounds.Y), W: float32(sp.Bounds.W), H: float32(sp.Bounds.H)},
		})
	}
	if plan != nil {
		out.Passes = make([]ctl.RDGPassSummary, 0, len(plan.Passes))
		for i, p := range plan.Passes {
			ps := ctl.RDGPassSummary{
				Index:     i,
				Kind:      rdgPassKindName(p.Kind),
				SpanStart: p.SpanStart,
				SpanCount: p.SpanCount,
			}
			if p.TargetIdx >= 0 && int(p.TargetIdx) < len(plan.Targets) {
				t := plan.Targets[p.TargetIdx]
				ps.TargetW = t.Width
				ps.TargetH = t.Height
				ps.Memoryless = t.Memoryless
			}
			out.Passes = append(out.Passes, ps)
		}
	}
	maxItems := min(len(sc.Items), 2048)
	out.Items = make([]ctl.FrameCaptureItem, 0, maxItems)
	for i := 0; i < maxItems; i++ {
		it := sc.Items[i]
		kind, aux, _ := scene.UnpackItemKind(it.Kind)
		xfIdx, _ := scene.UnpackXFFlags(it.XFFlags)
		var nid uint64
		if i < len(devItemToNode) {
			nid = devItemToNode[i]
		}
		var b geom.RectF
		if i < len(sc.Bounds) && int(xfIdx) < len(sc.Transforms) {
			cb := sc.Bounds[i]
			lr := geom.RectF{X: float64(cb.LX0), Y: float64(cb.LY0), W: float64(cb.LX1 - cb.LX0), H: float64(cb.LY1 - cb.LY0)}
			if sr, ok := scene.ProjectRectH(sc.Transforms[xfIdx], lr); ok {
				b = sr
			}
		}
		if b.W <= 0 || b.H <= 0 {
			lr := geom.RectF{X: float64(it.Geom[0]), Y: float64(it.Geom[1]), W: float64(it.Geom[2]), H: float64(it.Geom[3])}
			if int(xfIdx) < len(sc.Transforms) {
				if sr, ok := scene.ProjectRectH(sc.Transforms[xfIdx], lr); ok {
					b = sr
				} else {
					b = lr
				}
			} else {
				b = lr
			}
		}
		out.Items = append(out.Items, ctl.FrameCaptureItem{
			Index:   i,
			Kind:    itemKindName(kind),
			Aux:     uint16(aux),
			ClipIdx: it.ClipIdx,
			XFIdx:   xfIdx,
			NodeID:  nid,
			Bounds:  ctl.Rect{X: float32(b.X), Y: float32(b.Y), W: float32(b.W), H: float32(b.H)},
			Opacity: it.Color0[3],
		})
	}
	return out
}

// SnapshotAtlasStats collects live atlas occupancy and image cache memory stats
// from res (holding res.AtlasLocker when present).
func SnapshotAtlasStats(res gpu.Resources) *ctl.AtlasStats {
	type tier struct {
		name string
		pa   *atlas.PagedAtlas
	}
	tiers := [3]tier{
		{name: "mask", pa: res.MaskAtlas},
		{name: "shape", pa: res.ShapeAtlas},
		{name: "color", pa: res.ColorAtlas},
	}
	out := &ctl.AtlasStats{
		Kinds: make([]ctl.AtlasKindStats, 0, len(tiers)),
	}
	if res.AtlasLocker != nil {
		res.AtlasLocker.Lock()
	}
	for _, t := range tiers {
		if t.pa == nil {
			continue
		}
		st := t.pa.Stats()
		out.Kinds = append(out.Kinds, ctl.AtlasKindStats{
			Kind:         t.name,
			Pages:        st.Pages,
			ActivePages:  st.ActivePages,
			PinnedPages:  st.PinnedPages,
			UsedArea:     st.UsedArea,
			TotalArea:    st.TotalArea,
			BackingBytes: st.BackingBytes,
		})
		if st.BackingBytes > 0 {
			out.TotalBytes += uint64(st.BackingBytes)
		}
	}
	if res.AtlasLocker != nil {
		res.AtlasLocker.Unlock()
	}
	if res.Images != nil {
		out.ImageCount = res.Images.Len()
		out.ImageBytes = res.Images.UsedBytes()
		out.TotalBytes += out.ImageBytes
	}
	return out
}

const (
	jankCaptureMatchMaxDeltaNS = int64(250 * time.Millisecond)
	jankCaptureSeqTieWindowNS  = int64(2 * time.Millisecond)
)

// MatchCaptureForJank correlates a jank frame (frameSeq, tsNS) with the closest
// recorded capture in captures within 250ms, breaking near-ties (<= 2ms) with
// an exact FrameSeq match.
func MatchCaptureForJank(frameSeq uint64, tsNS int64, captures []ctl.FrameCaptureSummary) *ctl.FrameCaptureSummary {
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

// XrayCommandDeps connects HandleXrayCommand to either a non-live Surface or a
// --live devhost Host.
type XrayCommandDeps struct {
	Store       *XrayStore
	Bundle      func() (ctl.XrayBundle, error)
	CaptureNow  func() (ctl.FrameCaptureSummary, bool, error)
	FallbackNow func() (any, error)
}

// HandleXrayCommand executes the canonical `xray [now|last|list|dump|clear|arm]`
// command shared by non-live and --live control servers.
func HandleXrayCommand(args []string, deps XrayCommandDeps) (any, error) {
	if len(args) == 0 {
		if deps.Bundle == nil {
			return ctl.XrayBundle{}, nil
		}
		return deps.Bundle()
	}
	sub := strings.ToLower(args[0])
	switch sub {
	case "now":
		if deps.CaptureNow != nil {
			sum, captured, err := deps.CaptureNow()
			if err != nil {
				return nil, err
			}
			if captured {
				return sum, nil
			}
		}
		if deps.Store != nil {
			if last, ok := deps.Store.Last(); ok {
				return last, nil
			}
		}
		if deps.FallbackNow != nil {
			return deps.FallbackNow()
		}
		return nil, errors.New("xray: no frame available")
	case "last":
		if deps.Store == nil {
			return nil, errors.New("xray: no captures recorded")
		}
		sum, ok := deps.Store.Last()
		if !ok {
			return nil, errors.New("xray: no captures recorded")
		}
		return sum, nil
	case "list":
		if deps.Store == nil {
			return []ctl.FrameCaptureSummary{}, nil
		}
		return deps.Store.List(), nil
	case "clear":
		if deps.Store != nil {
			deps.Store.Clear()
		}
		return map[string]any{"cleared": true}, nil
	case "arm":
		if deps.Store != nil {
			deps.Store.ArmCapture()
		}
		return map[string]any{"armed": true}, nil
	case "dump":
		if deps.Store == nil {
			return nil, errors.New("xray: no matching capture found")
		}
		var id uint64
		if len(args) > 1 {
			v, err := strconv.ParseUint(args[1], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid capture id %q", args[1])
			}
			id = v
		}
		dump, ok := deps.Store.DumpByID(id)
		if !ok {
			return nil, errors.New("xray: no matching capture found")
		}
		return dump, nil
	default:
		return nil, fmt.Errorf("unknown xray subcommand %q (expected now|last|list|dump|clear|arm)", sub)
	}
}

// CaptureCommandDeps connects HandleCaptureCommand to either a non-live Surface
// or a --live devhost Host.
type CaptureCommandDeps struct {
	Store     *XrayStore
	Snap      func() (ctl.FrameCaptureSummary, bool, error)
	SetScrub  func(id uint64, maxItems, maxSpans int) error
	ExitScrub func()
	Export    func(path string) (int, error)
}

// HandleCaptureCommand executes the canonical `capture [list|snap|scrub|exit|export]`
// command shared by non-live and --live control servers.
func HandleCaptureCommand(args []string, deps CaptureCommandDeps) (any, error) {
	if deps.Store == nil {
		return nil, errors.New("capture: store unavailable")
	}
	sub := "list"
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	switch sub {
	case "list":
		return deps.Store.List(), nil
	case "snap":
		if deps.Snap == nil {
			return nil, errors.New("capture snap: no frame available")
		}
		sum, ok, err := deps.Snap()
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("capture snap: no frame available")
		}
		return sum, nil
	case "scrub":
		if len(args) < 2 {
			return nil, errors.New("usage: capture scrub <id> [maxItems [maxSpans]]")
		}
		if args[1] == "exit" || args[1] == "off" {
			if deps.ExitScrub != nil {
				deps.ExitScrub()
			}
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
		if deps.SetScrub == nil {
			return nil, errors.New("capture scrub: unsupported")
		}
		if err := deps.SetScrub(id, maxItems, maxSpans); err != nil {
			return nil, err
		}
		return map[string]any{"scrubbing": true, "capture_id": id, "max_items": maxItems, "max_spans": maxSpans}, nil
	case "exit":
		if deps.ExitScrub != nil {
			deps.ExitScrub()
		}
		return map[string]any{"scrubbing": false}, nil
	case "export":
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
			return nil, errors.New("usage: capture export <path.etch-snap>")
		}
		if deps.Export == nil {
			return nil, errors.New("capture export: unsupported in this mode (requires --live snap recorder)")
		}
		frames, err := deps.Export(args[1])
		if err != nil {
			return nil, err
		}
		return map[string]any{"exported": args[1], "frames": frames}, nil
	default:
		return nil, fmt.Errorf("unknown capture subcommand %q (expected list|snap|scrub|exit|export)", sub)
	}
}
