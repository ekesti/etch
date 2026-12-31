package gpu

import (
	"log/slog"
	"sync/atomic"
	"time"

	"ekesti.dev/etch/internal/capwarn"
	"ekesti.dev/etch/internal/logging"
)

// DefaultWarnInterval is the minimum interval between repeated GPU cap warnings.
const DefaultWarnInterval = 5 * time.Second

var (
	rdgLog                = logging.New("GPU")
	cacheLayerWarnLimiter WarnLimiter
)

// WarnLimiter provides lock-free, zero-allocation rate limiting for loud runtime warnings.
type WarnLimiter struct {
	lastNS     atomic.Int64
	suppressed atomic.Uint64
}

// Allow reports whether a warning should be emitted now for the given interval.
// When emit is true, suppressed is the number of occurrences suppressed since the
// previous emitted warning.
func (l *WarnLimiter) Allow(interval time.Duration) (emit bool, suppressed uint64) {
	if l == nil {
		return true, 0
	}
	now := time.Now().UnixNano()
	if now <= 0 {
		now = 1
	}
	prev := l.lastNS.Load()
	if prev != 0 && interval > 0 && now-prev < interval.Nanoseconds() {
		l.suppressed.Add(1)
		return false, 0
	}
	if l.lastNS.CompareAndSwap(prev, now) {
		return true, l.suppressed.Swap(0)
	}
	l.suppressed.Add(1)
	return false, 0
}

// Reset clears l's rate-limiting state. Intended for deterministic tests.
func (l *WarnLimiter) Reset() {
	if l == nil {
		return
	}
	l.lastNS.Store(0)
	l.suppressed.Store(0)
}

// ResetCacheLayerWarnLimiter clears the global CacheLayer warning limiter for tests.
func ResetCacheLayerWarnLimiter() {
	cacheLayerWarnLimiter.Reset()
}

// WarnCacheLayerOversize emits a loud rate-limited warning when a CacheLayer
// exceeds the backend's maximum texture dimension and falls back to uncached rendering.
func WarnCacheLayerOversize(cw, ch, maxDim uint32) {
	capwarn.Add(capwarn.GPUCacheLayerSize, 1)
	if emit, suppressed := cacheLayerWarnLimiter.Allow(DefaultWarnInterval); emit {
		rdgLog.Warn("CacheLayer exceeds MaxTextureSize; falling back to uncached rendering",
			"width_px", cw,
			"height_px", ch,
			"max_texture_size", maxDim,
			"suppressed", suppressed,
		)
	}
}

// WarnBoundTexturesDropped emits a loud rate-limited warning when a GPU backend
// exceeds its per-frame bound-texture slot cap and drops additional textures.
func WarnBoundTexturesDropped(logger *slog.Logger, limiter *WarnLimiter, dropped uint32, maxBound int) {
	if dropped == 0 {
		return
	}
	capwarn.Add(capwarn.GPUTextures, uint64(dropped))
	if emit, suppressed := limiter.Allow(DefaultWarnInterval); emit {
		if logger == nil {
			logger = rdgLog
		}
		logger.Warn("per-frame bound texture limit reached; dropping excess textures",
			"dropped", dropped,
			"limit", maxBound,
			"suppressed", suppressed,
		)
	}
}
