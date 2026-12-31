// Package capwarn tracks and emits rate-limited structured warnings whenever
// internal fixed-width scene, encoder, culling, or GPU capacity caps overflow.
//
// It depends only on internal/logging so low-level packages (internal/gfx/*,
// internal/rt, internal/gpu/*) and L2 (ui) can all record or observe hits
// without import cycles.
package capwarn

import (
	"sync/atomic"
	"time"

	"ekesti.dev/etch/internal/logging"
)

// Code identifies a fixed-width capacity limit that can overflow at runtime.
type Code uint8

const (
	// Transforms overflows when a frame exceeds 65,536 uint16 transform slots.
	Transforms Code = iota
	// Params overflows when a frame/segment exceeds 65,535 uint16 param slots.
	Params
	// Brushes overflows when a frame/segment exceeds 65,535 uint16 brush slots.
	Brushes
	// GradStops overflows when gradient stop offsets exceed 65,535 uint16 slots.
	GradStops
	// CustomBindings overflows when custom texture bindings exceed 65,535 uint16 slots.
	CustomBindings
	// GlyphMetrics overflows when glyph metric table entries exceed 65,535 uint16 slots.
	GlyphMetrics
	// CurveShapes overflows when CurveTable interned shapes reach 65,535 uint16 slots.
	CurveShapes
	// CurveSegs overflows when a single interned curve shape exceeds 65,535 quadratic segments.
	CurveSegs
	// DrawItems overflows when a scene exceeds the 20-bit draw-index item cap (1,048,576 items).
	DrawItems
	// GPUTextures overflows when a frame exceeds the bound GPU texture table cap.
	GPUTextures
	// GPUCacheLayerSize overflows when a CacheLayer target exceeds the GPU texture size limit.
	GPUCacheLayerSize

	// CodeCount is the total number of registered capacity warning codes.
	CodeCount
)

// Meta describes one capacity limit code for structured logging and DevWarnings.
type Meta struct {
	Code    Code
	Name    string
	Limit   uint64
	Summary string
	Hint    string
}

// Entry is a point-in-time snapshot of a triggered capacity warning code.
type Entry struct {
	Meta
	Count  uint64
	Logged uint64
}

var metas = [CodeCount]Meta{
	Transforms: {
		Code:    Transforms,
		Name:    "cap_transforms",
		Limit:   65536,
		Summary: "scene transform table hit uint16 limit (65,536); extra transforms dropped",
		Hint:    "Avoid pushing per-segment transforms in hot Canvas loops (use Canvas.Line/Capsule/Polyline) or batch geometry.",
	},
	Params: {
		Code:    Params,
		Name:    "cap_params",
		Limit:   65535,
		Summary: "scene dynamic param table hit uint16 limit (65,535); extra dynamic params dropped",
		Hint:    "Reduce per-item animated param bindings or share channels/static colors across large lists.",
	},
	Brushes: {
		Code:    Brushes,
		Name:    "cap_brushes",
		Limit:   65535,
		Summary: "scene brush table hit uint16 limit (65,535); extra gradient/stripe brushes dropped",
		Hint:    "Reduce distinct gradient/stripe brush instances per frame or cache static regions.",
	},
	GradStops: {
		Code:    GradStops,
		Name:    "cap_grad_stops",
		Limit:   65535,
		Summary: "scene gradient stop table hit uint16 limit (65,535); stop offsets clamped",
		Hint:    "Reduce total gradient stops per frame or use fewer stops per gradient brush.",
	},
	CustomBindings: {
		Code:    CustomBindings,
		Name:    "cap_custom_bindings",
		Limit:   65535,
		Summary: "scene custom shader texture binding table hit uint16 limit (65,535); extra bindings dropped",
		Hint:    "Batch custom shader draws or reduce per-frame custom texture bindings.",
	},
	GlyphMetrics: {
		Code:    GlyphMetrics,
		Name:    "cap_glyph_metrics",
		Limit:   65535,
		Summary: "scene glyph metric table hit uint16 limit (65,535); extra glyph metrics clamped",
		Hint:    "Reduce distinct font/size/glyph combinations emitted in a single frame.",
	},
	CurveShapes: {
		Code:    CurveShapes,
		Name:    "cap_curve_shapes",
		Limit:   65535,
		Summary: "CurveTable hit uint16 shape limit (65,535); extra vector paths dropped",
		Hint:    "Reuse identical svg.Path values, use Canvas.Capsule/Polyline for strokes, or compact unused curves.",
	},
	CurveSegs: {
		Code:    CurveSegs,
		Name:    "cap_curve_segs",
		Limit:   65535,
		Summary: "CurveTable shape exceeded uint16 segment limit (65,535); vector path dropped",
		Hint:    "Split huge vector paths into smaller subpaths or use Canvas.Polyline/Capsule primitives.",
	},
	DrawItems: {
		Code:    DrawItems,
		Name:    "cap_draw_items",
		Limit:   1 << 20,
		Summary: "scene exceeded 20-bit draw-index item limit (1,048,576); trailing items clamped",
		Hint:    "Cull or virtualize offscreen geometry so fewer than 1,048,576 items are emitted per scene.",
	},
	GPUTextures: {
		Code:    GPUTextures,
		Name:    "gpu_texture_cap",
		Limit:   48,
		Summary: "frame exceeded bound GPU texture limit; excess textured draws dropped",
		Hint:    "Consolidate textures into atlases or reduce simultaneous distinct textures visible in one frame.",
	},
	GPUCacheLayerSize: {
		Code:    GPUCacheLayerSize,
		Name:    "gpu_cache_layer_too_large",
		Limit:   0,
		Summary: "CacheLayer target exceeded GPU max texture dimension; falling back to uncached rendering",
		Hint:    "Avoid caching oversized subtrees or split large canvases into tiled regions.",
	},
}

const defaultLogIntervalNS = int64(10 * time.Second)

type slot struct {
	count     atomic.Uint64
	logCount  atomic.Uint64
	lastLogNS atomic.Int64
}

var (
	log        = logging.New("Capacity")
	epoch      = time.Now()
	anyHit     atomic.Bool
	slots      [CodeCount]slot
	intervalNS atomic.Int64
	clockFn    atomic.Pointer[func() int64]
)

func init() {
	intervalNS.Store(defaultLogIntervalNS)
}

func nowNS() int64 {
	if fn := clockFn.Load(); fn != nil && *fn != nil {
		return (*fn)()
	}
	ns := time.Since(epoch).Nanoseconds()
	if ns <= 0 {
		return 1
	}
	return ns
}

// MetaOf returns the static metadata for code.
func MetaOf(code Code) Meta {
	if code >= CodeCount {
		return Meta{}
	}
	return metas[code]
}

// Hit records a single overflow event for code.
func Hit(code Code) { Add(code, 1) }

// Add records n overflow events for code and emits a rate-limited structured
// warning at most once per log interval (10s default). Lock-free and safe from
// any goroutine; n == 0 is a zero-cost no-op.
func Add(code Code, n uint64) {
	if n == 0 || code >= CodeCount {
		return
	}
	s := &slots[code]
	total := s.count.Add(n)
	if !anyHit.Load() {
		anyHit.Store(true)
	}
	now := nowNS()
	iv := intervalNS.Load()
	prev := s.lastLogNS.Load()
	if prev == 0 || now-prev >= iv {
		if s.lastLogNS.CompareAndSwap(prev, now) {
			s.logCount.Add(1)
			m := metas[code]
			if m.Limit > 0 {
				log.Warn(m.Summary, "code", m.Name, "dropped", n, "total", total, "limit", m.Limit)
			} else {
				log.Warn(m.Summary, "code", m.Name, "dropped", n, "total", total)
			}
		}
	}
}

// HasAny reports whether any capacity warning has fired since startup or Reset.
func HasAny() bool { return anyHit.Load() }

// Count returns the cumulative number of overflow events recorded for code.
func Count(code Code) uint64 {
	if code >= CodeCount {
		return 0
	}
	return slots[code].count.Load()
}

// LogCount returns how many rate-limited log lines have been emitted for code.
func LogCount(code Code) uint64 {
	if code >= CodeCount {
		return 0
	}
	return slots[code].logCount.Load()
}

// Snapshot returns entries for every code with Count > 0.
func Snapshot() []Entry {
	if !anyHit.Load() {
		return nil
	}
	var out []Entry
	for c := range CodeCount {
		if cnt := slots[c].count.Load(); cnt > 0 {
			out = append(out, Entry{
				Meta:   metas[c],
				Count:  cnt,
				Logged: slots[c].logCount.Load(),
			})
		}
	}
	return out
}

// Reset clears all counters and rate-limit windows (intended for tests).
func Reset() {
	for i := range slots {
		slots[i].count.Store(0)
		slots[i].logCount.Store(0)
		slots[i].lastLogNS.Store(0)
	}
	anyHit.Store(false)
}
