package etch

import (
	"sync"
	"testing"

	"ekesti.dev/etch/gfx/gpu"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/rt"
)

func TestWindowFrameStatsSnapshot(t *testing.T) {
	// 1. Nil, empty, and destroyed windows return zero FrameStats safely.
	var nilWin *Window
	if st := nilWin.FrameStats(); st != (gpu.FrameStats{}) {
		t.Fatalf("nil Window.FrameStats = %+v, want zero", st)
	}
	w := &Window{}
	if st := w.FrameStats(); st != (gpu.FrameStats{}) {
		t.Fatalf("no-content Window.FrameStats = %+v, want zero", st)
	}

	// 2. Wire an rt.Surface via content.Conn and verify read-only snapshot semantics + concurrency.
	surf := rt.NewSurface(nil, 200, 100, 2)
	defer surf.Destroy()

	conn := &content.Conn{FrameStats: surf.FrameStats}
	w.conn.Store(conn)

	want := gpu.FrameStats{
		Draws:             12,
		Instances:         340,
		UploadedBytes:     4096,
		CachedLayerHits:   3,
		CachedLayerMisses: 1,
		CacheLayerRejects: 2,
		DroppedTextures:   4,
		EncodeNS:          250_000,
		CPUEncodeUS:       250.0,
		GPUDurationUS:     812.5,
	}
	surf.RecordFrameStats(want)

	got := w.FrameStats()
	if got != want {
		t.Fatalf("Window.FrameStats = %+v, want %+v", got, want)
	}
	// Mutating the returned value must not affect subsequent snapshots.
	got.Draws = 999
	if again := w.FrameStats(); again.Draws != want.Draws {
		t.Fatalf("mutating snapshot affected source: got Draws=%d, want %d", again.Draws, want.Draws)
	}

	// Concurrent readers & writers must be race-free.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				_ = w.FrameStats()
			}
		}()
	}
	for i := range uint32(100) {
		next := want
		next.Draws = i
		surf.RecordFrameStats(next)
	}
	wg.Wait()

	// 3. Destroyed window returns zero FrameStats.
	w.destroyed.Store(true)
	if st := w.FrameStats(); st != (gpu.FrameStats{}) {
		t.Fatalf("destroyed Window.FrameStats = %+v, want zero", st)
	}
}
