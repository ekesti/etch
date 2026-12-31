package capwarn

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/logging"
)

type captureHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	h.records = append(h.records, r.Clone())
	h.mu.Unlock()
	return nil
}
func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler      { return h }
func (h *captureHandler) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.records)
}

func TestRateLimitedLoggingAndCounters(t *testing.T) {
	Reset()
	t.Cleanup(func() {
		clockFn.Store(nil)
		logging.SetLogger(nil)
		Reset()
	})

	var now atomic.Int64
	now.Store(int64(time.Second))
	fn := func() int64 { return now.Load() }
	clockFn.Store(&fn)

	ch := &captureHandler{}
	logging.SetLogger(slog.New(ch))

	if HasAny() {
		t.Fatal("HasAny() = true after Reset, want false")
	}

	// Zero-count Add is a no-op.
	Add(Transforms, 0)
	if HasAny() || Count(Transforms) != 0 || ch.count() != 0 {
		t.Fatalf("Add(0) had side effects: hasAny=%v count=%d logs=%d", HasAny(), Count(Transforms), ch.count())
	}

	// Burst of 500 hits within the 10s window logs exactly once and counts all 500.
	for range 500 {
		Hit(Transforms)
	}
	if !HasAny() {
		t.Fatal("HasAny() = false after Hit")
	}
	if got := Count(Transforms); got != 500 {
		t.Fatalf("Count(Transforms) = %d, want 500", got)
	}
	if got := LogCount(Transforms); got != 1 {
		t.Fatalf("LogCount(Transforms) = %d, want 1", got)
	}
	if got := ch.count(); got != 1 {
		t.Fatalf("captured warn records = %d, want 1", got)
	}

	// Distinct code logs independently.
	Add(GPUTextures, 4)
	Add(GPUTextures, 3)
	if got := Count(GPUTextures); got != 7 {
		t.Fatalf("Count(GPUTextures) = %d, want 7", got)
	}
	if got := LogCount(GPUTextures); got != 1 {
		t.Fatalf("LogCount(GPUTextures) = %d, want 1", got)
	}
	if got := ch.count(); got != 2 {
		t.Fatalf("captured warn records = %d, want 2", got)
	}

	// Advancing clock by 9s still suppresses Transforms.
	now.Add(int64(9 * time.Second))
	Hit(Transforms)
	if got := LogCount(Transforms); got != 1 {
		t.Fatalf("LogCount(Transforms) after 9s = %d, want 1", got)
	}

	// Advancing past 10s allows a second warning.
	now.Add(int64(2 * time.Second))
	Hit(Transforms)
	if got := Count(Transforms); got != 502 {
		t.Fatalf("Count(Transforms) = %d, want 502", got)
	}
	if got := LogCount(Transforms); got != 2 {
		t.Fatalf("LogCount(Transforms) after 11s = %d, want 2", got)
	}
	if got := ch.count(); got != 3 {
		t.Fatalf("captured warn records = %d, want 3", got)
	}

	snap := Snapshot()
	if len(snap) != 2 {
		t.Fatalf("Snapshot() len = %d, want 2 (%+v)", len(snap), snap)
	}
	if snap[0].Name != "cap_transforms" || snap[0].Count != 502 {
		t.Fatalf("snap[0] = %+v, want cap_transforms count=502", snap[0])
	}
	if snap[1].Name != "gpu_texture_cap" || snap[1].Count != 7 {
		t.Fatalf("snap[1] = %+v, want gpu_texture_cap count=7", snap[1])
	}
}

func TestConcurrentAddIsRaceFreeAndRateLimited(t *testing.T) {
	Reset()
	t.Cleanup(func() {
		logging.SetLogger(nil)
		Reset()
	})
	ch := &captureHandler{}
	logging.SetLogger(slog.New(ch))

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 250 {
				Hit(GPUCacheLayerSize)
			}
		}()
	}
	wg.Wait()

	if got := Count(GPUCacheLayerSize); got != 2000 {
		t.Fatalf("Count(GPUCacheLayerSize) = %d, want 2000", got)
	}
	if got := LogCount(GPUCacheLayerSize); got != 1 {
		t.Fatalf("LogCount(GPUCacheLayerSize) = %d, want 1", got)
	}
	if got := ch.count(); got != 1 {
		t.Fatalf("captured warn records = %d, want 1", got)
	}
}
