package gpu

import (
	"math"
	"sync"
	"sync/atomic"
	"testing"
)

func TestTextureRegistryLifecycleRetireRingAndWatch(t *testing.T) {
	t.Parallel()
	r := NewTextureRegistry()
	defer r.Close()

	var rel1, rel2, rel3 atomic.Int32
	var watchCalls atomic.Int32

	h, ok := r.Register(ExternalTextureDesc{
		Kind:      ExternalHandleSoftwareBuffer,
		Width:     64,
		Height:    32,
		Format:    TexFormatRGBA8Premul,
		OnRelease: func() { rel1.Add(1) },
	})
	if !ok || !h.Valid() || TextureGen(h) != 1 {
		t.Fatalf("unexpected Register result: h=%+v ok=%v", h, ok)
	}
	unwatch := r.Watch(TextureID(h), func() { watchCalls.Add(1) })

	h2, ok := r.Update(h, ExternalTextureDesc{
		Kind:      ExternalHandleSoftwareBuffer,
		Width:     128,
		Height:    64,
		Format:    TexFormatNV12,
		OnRelease: func() { rel2.Add(1) },
	})
	if !ok || TextureID(h2) != TextureID(h) || TextureGen(h2) != 2 {
		t.Fatalf("unexpected Update handle: %+v ok=%v", h2, ok)
	}
	if watchCalls.Load() != 1 {
		t.Fatalf("expected 1 watch callback on Update, got %d", watchCalls.Load())
	}

	// Old frame 1 must NOT release until inFlightRetireFrames (3) AdvanceFrame calls elapse.
	r.AdvanceFrame()
	r.AdvanceFrame()
	if rel1.Load() != 0 {
		t.Fatalf("premature release after 2 frames: %d", rel1.Load())
	}
	r.AdvanceFrame()
	if rel1.Load() != 1 {
		t.Fatalf("expected release on 3rd frame, got %d", rel1.Load())
	}

	// Update again while watching, then unwatch idempotently and update again.
	h3, ok := r.Update(h2, ExternalTextureDesc{
		Kind:      ExternalHandleSoftwareBuffer,
		Width:     128,
		Height:    64,
		Format:    TexFormatBGRA8Premul,
		OnRelease: func() { rel3.Add(1) },
	})
	if !ok || TextureGen(h3) != 3 || watchCalls.Load() != 2 {
		t.Fatalf("unexpected 2nd Update: h=%+v watch=%d", h3, watchCalls.Load())
	}
	unwatch()
	unwatch()

	if !r.DeleteHandle(h3) {
		t.Fatal("expected DeleteHandle to succeed")
	}
	if watchCalls.Load() != 2 {
		t.Fatalf("expected unwatched callback not to fire after unwatch, got %d", watchCalls.Load())
	}
	if _, exists := r.Get(TextureID(h3)); exists {
		t.Fatal("expected deleted texture slot not found")
	}

	// Close flushes remaining retired and active callbacks cleanly.
	r.Close()
	if rel2.Load() != 1 || rel3.Load() != 1 {
		t.Fatalf("expected rel2=1 rel3=1 after Close, got %d, %d", rel2.Load(), rel3.Load())
	}
}

func TestTextureRegistryConcurrentRace(t *testing.T) {
	t.Parallel()
	r := NewTextureRegistry()
	defer r.Close()

	h := r.Alloc()
	if !h.Valid() {
		t.Fatal("expected valid Alloc handle")
	}
	var releases atomic.Int64
	var watches atomic.Int64
	unwatch := r.Watch(TextureID(h), func() { watches.Add(1) })
	defer unwatch()

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		cur := h
		for range 80 {
			next, ok := r.Update(cur, ExternalTextureDesc{
				Kind:      ExternalHandleSoftwareBuffer,
				Width:     16,
				Height:    16,
				OnRelease: func() { releases.Add(1) },
			})
			if ok {
				cur = next
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 80 {
			_, _ = r.Get(TextureID(h))
			_ = r.WriteEpoch()
		}
	}()
	go func() {
		defer wg.Done()
		for range 80 {
			r.AdvanceFrame()
		}
	}()
	wg.Wait()
	r.Close()
	if releases.Load() != 80 {
		t.Fatalf("expected all 80 generation releases invoked, got %d", releases.Load())
	}
	if watches.Load() != 80 {
		t.Fatalf("expected 80 watch notifications, got %d", watches.Load())
	}
}

func TestTextureRegistryFenceGatedRetirement(t *testing.T) {
	t.Parallel()
	r := NewTextureRegistry()
	defer r.Close()

	var rel1, rel2 atomic.Int32
	h1, ok := r.Register(ExternalTextureDesc{
		Kind:      ExternalHandleIOSurface,
		Width:     64,
		Height:    64,
		Format:    TexFormatBGRA8Premul,
		OnRelease: func() { rel1.Add(1) },
	})
	if !ok {
		t.Fatal("Register h1 failed")
	}

	// Update moves gen 1 into retired queue; pinning fence 5 must hold OnRelease
	// even after 3+ AdvanceFrame calls until CompleteFence(5) arrives.
	h2, ok := r.Update(h1, ExternalTextureDesc{
		Kind:      ExternalHandleIOSurface,
		Width:     64,
		Height:    64,
		Format:    TexFormatBGRA8Premul,
		OnRelease: func() { rel2.Add(1) },
	})
	if !ok || TextureGen(h2) != 2 {
		t.Fatalf("Update failed: h2=%+v ok=%v", h2, ok)
	}
	r.RetireOnFence(TextureID(h1), 5)
	for range 4 {
		r.AdvanceFrame()
	}
	if rel1.Load() != 0 {
		t.Fatalf("gen 1 released prematurely before fence 5: %d", rel1.Load())
	}
	r.CompleteFence(4)
	if rel1.Load() != 0 {
		t.Fatalf("gen 1 released at fence 4 < 5: %d", rel1.Load())
	}
	r.CompleteFence(5)
	if rel1.Load() != 1 || r.Snapshot().CompletedFence != 5 {
		t.Fatalf("expected gen 1 released at fence 5, rel1=%d fence=%d", rel1.Load(), r.Snapshot().CompletedFence)
	}

	// Pinning fence 9 on live slot before Delete also gates release on fence 9.
	r.RetireOnFence(TextureID(h2), 9)
	if !r.DeleteHandle(h2) {
		t.Fatal("DeleteHandle failed")
	}
	r.CompleteFence(8)
	if rel2.Load() != 0 {
		t.Fatalf("gen 2 released at fence 8 < 9: %d", rel2.Load())
	}
	r.CompleteFence(9)
	if rel2.Load() != 1 {
		t.Fatalf("expected gen 2 released at fence 9, rel2=%d", rel2.Load())
	}
}

func TestTextureRegistryRejectsStaleGenHandle(t *testing.T) {
	t.Parallel()
	r := NewTextureRegistry()
	defer r.Close()

	h1, ok := r.Register(ExternalTextureDesc{
		Kind: ExternalHandleSoftwareBuffer, Width: 16, Height: 16, Format: TexFormatRGBA8Premul,
	})
	if !ok || !h1.Valid() {
		t.Fatal("Register failed")
	}
	h2, ok := r.Update(h1, ExternalTextureDesc{
		Kind: ExternalHandleSoftwareBuffer, Width: 32, Height: 32, Format: TexFormatRGBA8Premul,
	})
	if !ok || TextureGen(h2) == TextureGen(h1) {
		t.Fatalf("Update failed: h1=%+v h2=%+v ok=%v", h1, h2, ok)
	}

	// Stale Update must be rejected and invoke incoming OnRelease immediately.
	var staleRel int
	if _, ok := r.Update(h1, ExternalTextureDesc{
		Kind: ExternalHandleSoftwareBuffer, Width: 64, Height: 64, Format: TexFormatRGBA8Premul,
		OnRelease: func() { staleRel++ },
	}); ok {
		t.Fatal("expected Update with stale TextureHandle to fail")
	}
	if staleRel != 1 {
		t.Fatalf("staleRel = %d, want 1", staleRel)
	}
	if entry, ok := r.Get(TextureID(h2)); !ok || entry.Desc.Width != 32 || entry.Gen != TextureGen(h2) {
		t.Fatalf("live texture slot corrupted after stale Update: %+v ok=%v", entry, ok)
	}

	// Stale DeleteHandle must be rejected and leave live slot intact.
	if r.DeleteHandle(h1) {
		t.Fatal("expected DeleteHandle with stale TextureHandle to fail")
	}
	if r.Len() != 1 {
		t.Fatalf("Len = %d, want 1 after rejected stale DeleteHandle", r.Len())
	}

	// Live h2 deletes cleanly.
	if !r.DeleteHandle(h2) || r.Len() != 0 {
		t.Fatalf("DeleteHandle(h2) failed or Len=%d", r.Len())
	}
}

func TestTextureRegistryUpdateVsRetireOnFenceRace(t *testing.T) {
	t.Parallel()

	t.Run("deterministic_encoding_frame_not_released_by_prev_fence", func(t *testing.T) {
		t.Parallel()
		r := NewTextureRegistry()
		defer r.Close()

		var rel1 atomic.Int32
		h1, ok := r.Register(ExternalTextureDesc{
			Kind: ExternalHandleIOSurface, Width: 64, Height: 64, Format: TexFormatBGRA8Premul,
			OnRelease: func() { rel1.Add(1) },
		})
		if !ok {
			t.Fatal("Register failed")
		}

		// Frame 5 uses gen 1 and binds fence 5.
		if _, ok := r.Get(TextureID(h1)); !ok {
			t.Fatal("Get failed")
		}
		r.RetireOnFence(TextureID(h1), 5)

		// Frame 6 starts encoding and reads gen 1 via Get(id).
		if entry, ok := r.Get(TextureID(h1)); !ok || entry.Gen != 1 {
			t.Fatalf("Get before Update = %+v ok=%v", entry, ok)
		}

		// Concurrently, producer updates slot to gen 2 BEFORE Frame 6 calls RetireOnFence(id, 6).
		if _, ok := r.Update(h1, ExternalTextureDesc{
			Kind: ExternalHandleIOSurface, Width: 64, Height: 64, Format: TexFormatBGRA8Premul,
		}); !ok {
			t.Fatal("Update failed")
		}

		// Frame 5 completes on GPU before Frame 6 submits -> gen 1 MUST NOT release!
		r.CompleteFence(5)
		if rel1.Load() != 0 {
			t.Fatalf("gen 1 released prematurely by CompleteFence(5) while Frame 6 was encoding it")
		}

		// Frame 6 binds fence 6 and completes -> gen 1 releases cleanly.
		r.RetireOnFence(TextureID(h1), 6)
		r.CompleteFence(6)
		if rel1.Load() != 1 {
			t.Fatalf("expected gen 1 released on CompleteFence(6), got %d", rel1.Load())
		}
	})

	t.Run("concurrent_update_get_retire_complete_race", func(t *testing.T) {
		t.Parallel()
		r := NewTextureRegistry()
		defer r.Close()

		type trackedBuf struct {
			released atomic.Bool
		}
		var mu sync.Mutex
		bufs := make(map[uintptr]*trackedBuf)

		makeDesc := func(id uintptr) ExternalTextureDesc {
			tb := &trackedBuf{}
			mu.Lock()
			bufs[id] = tb
			mu.Unlock()
			return ExternalTextureDesc{
				Kind:      ExternalHandleSoftwareBuffer,
				Width:     16,
				Height:    16,
				Handle:    id,
				OnRelease: func() { tb.released.Store(true) },
			}
		}

		h, ok := r.Register(makeDesc(1))
		if !ok {
			t.Fatal("Register failed")
		}

		var stop atomic.Bool
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			cur := h
			for i := uintptr(2); !stop.Load() && i < 200; i++ {
				if next, ok := r.Update(cur, makeDesc(i)); ok {
					cur = next
				}
			}
		}()

		for f := uint64(1); f <= 120; f++ {
			entry, ok := r.Get(TextureID(h))
			if !ok {
				continue
			}
			// Simulate previous frame completing while current frame is still encoding entry.
			if f > 1 {
				r.CompleteFence(f - 1)
			}
			mu.Lock()
			tb := bufs[entry.Desc.Handle]
			mu.Unlock()
			if tb != nil && tb.released.Load() {
				stop.Store(true)
				wg.Wait()
				t.Fatalf("frame %d observed premature OnRelease while encoding handle %d", f, entry.Desc.Handle)
			}
			r.RetireOnFence(TextureID(h), f)
			r.AdvanceFrame()
		}
		stop.Store(true)
		wg.Wait()
	})
}

func TestTextureRegistryCompleteFenceMaxUint64Survival(t *testing.T) {
	t.Parallel()
	r := NewTextureRegistry()
	defer r.Close()

	var relA, relB, relPost atomic.Int32
	hA, ok := r.Register(ExternalTextureDesc{
		Kind: ExternalHandleIOSurface, Width: 32, Height: 32, Format: TexFormatBGRA8Premul,
		OnRelease: func() { relA.Add(1) },
	})
	if !ok {
		t.Fatal("Register hA failed")
	}
	hB, ok := r.Register(ExternalTextureDesc{
		Kind: ExternalHandleIOSurface, Width: 32, Height: 32, Format: TexFormatBGRA8Premul,
		OnRelease: func() { relB.Add(1) },
	})
	if !ok {
		t.Fatal("Register hB failed")
	}

	// Renderer B has hB in flight on fence 5.
	r.RetireOnFence(TextureID(hB), 5)
	hB2, ok := r.Update(hB, ExternalTextureDesc{
		Kind: ExternalHandleIOSurface, Width: 32, Height: 32, Format: TexFormatBGRA8Premul,
	})
	if !ok {
		t.Fatal("Update hB failed")
	}

	// Renderer A resizes/destroys and calls CompleteFence(^uint64(0)).
	r.CompleteFence(^uint64(0))
	if cf := r.Snapshot().CompletedFence; cf == math.MaxUint64 {
		t.Fatalf("CompleteFence(^uint64(0)) poisoned CompletedFence to MaxUint64")
	}
	if relB.Load() != 0 {
		t.Fatalf("CompleteFence(^uint64(0)) prematurely released renderer B's in-flight texture")
	}

	// Post-resize survival: new fenced retirement on hA must still wait for CompleteFence(6).
	r.RetireOnFence(TextureID(hA), 6)
	hA2, ok := r.Update(hA, ExternalTextureDesc{
		Kind: ExternalHandleIOSurface, Width: 32, Height: 32, Format: TexFormatBGRA8Premul,
		OnRelease: func() { relPost.Add(1) },
	})
	if !ok {
		t.Fatal("Update hA failed")
	}
	r.CompleteFence(5)
	if relB.Load() != 1 {
		t.Fatalf("expected relB=1 at fence 5, got %d", relB.Load())
	}
	if relA.Load() != 0 {
		t.Fatalf("expected relA=0 at fence 5 < 6, got %d", relA.Load())
	}
	r.CompleteFence(6)
	if relA.Load() != 1 {
		t.Fatalf("expected relA=1 at fence 6, got %d", relA.Load())
	}

	// Even after deleting all live slots, CompleteFence(^uint64(0)) drains safely
	// without latching MaxUint64, so future registrations remain fence-gated.
	r.RetireOnFence(TextureID(hA2), 7)
	r.DeleteHandle(hA2)
	r.DeleteHandle(hB2)
	r.CompleteFence(^uint64(0))
	if relPost.Load() != 1 {
		t.Fatalf("expected relPost=1 drained when no live slots remain, got %d", relPost.Load())
	}
	if cf := r.Snapshot().CompletedFence; cf == math.MaxUint64 {
		t.Fatalf("CompletedFence poisoned to MaxUint64 after empty drain")
	}
	var relLater atomic.Int32
	hLater, ok := r.Register(ExternalTextureDesc{
		Kind: ExternalHandleIOSurface, Width: 16, Height: 16, Format: TexFormatBGRA8Premul,
		OnRelease: func() { relLater.Add(1) },
	})
	if !ok {
		t.Fatal("Register hLater failed")
	}
	r.RetireOnFence(TextureID(hLater), 9)
	r.DeleteHandle(hLater)
	r.AdvanceFrame()
	if relLater.Load() != 0 {
		t.Fatalf("future fenced slot released prematurely after prior MaxUint64 call")
	}
	r.CompleteFence(9)
	if relLater.Load() != 1 {
		t.Fatalf("expected relLater=1 at fence 9, got %d", relLater.Load())
	}
}

type mockFenceTracker struct {
	gen, sub, comp atomic.Uint64
	alive          atomic.Bool
}

func (m *mockFenceTracker) FrameFenceState() (uint64, uint64, uint64, bool) {
	return m.gen.Load(), m.sub.Load(), m.comp.Load(), m.alive.Load()
}

func TestPSORetirerMultiRendererLifecycle(t *testing.T) {
	t.Parallel()
	var pr PSORetirer[int]
	r1 := &mockFenceTracker{}
	r2 := &mockFenceTracker{}
	r1.alive.Store(true)
	r2.alive.Store(true)
	r1.sub.Store(2)
	r1.comp.Store(1) // in-flight submitted frame 2 (Metal/idle style)
	r2.gen.Store(3)  // odd gen: actively encoding frame before submit (Vulkan/D3D12 style)
	pr.Register(r1)
	pr.Register(r2)

	var released []int
	rel := func(v int) { released = append(released, v) }

	pr.Retire(42, rel)
	if len(released) != 0 {
		t.Fatalf("released prematurely: %v", released)
	}
	r1.comp.Store(2)
	pr.Drain(false, rel)
	if len(released) != 0 {
		t.Fatalf("released while r2 still encoding gen 3: %v", released)
	}
	r2.sub.Store(5)
	r2.gen.Store(4) // submitted fence 5
	pr.Drain(false, rel)
	if len(released) != 0 {
		t.Fatalf("released before r2 completed fence 5: %v", released)
	}
	r2.comp.Store(5)
	pr.Drain(false, rel)
	if len(released) != 1 || released[0] != 42 {
		t.Fatalf("expected 42 released, got %v", released)
	}

	// Unregister unblocks waiting PSOs cleanly.
	r1.sub.Store(9)
	pr.Retire(99, rel)
	pr.Unregister(r1, rel)
	if len(released) != 2 || released[1] != 99 {
		t.Fatalf("expected 99 released on Unregister, got %v", released)
	}
}

func TestTextureRegistryMultiTimelineIsolation(t *testing.T) {
	t.Parallel()
	r := NewTextureRegistry()
	defer r.Close()

	tA := r.RegisterTimeline()
	tB := r.RegisterTimeline()
	if tA == 0 || tB == 0 || tA == tB {
		t.Fatalf("expected distinct non-zero timeline IDs, got tA=%d tB=%d", tA, tB)
	}

	var rel1, rel2 atomic.Int32
	h1, ok := r.Register(ExternalTextureDesc{
		Kind:      ExternalHandleIOSurface,
		Width:     64,
		Height:    64,
		Format:    TexFormatBGRA8Premul,
		OnRelease: func() { rel1.Add(1) },
	})
	if !ok {
		t.Fatal("Register h1 failed")
	}
	id := TextureID(h1)

	// Peek and Has must NOT latch any timeline bind.
	if !r.Has(id) {
		t.Fatal("Has(id) = false, want true")
	}
	if e, ok := r.Peek(id); !ok || e.Gen != 1 {
		t.Fatalf("Peek(id) = (%+v, %v), want gen 1", e, ok)
	}

	// Renderer A is at fence 1000; Renderer B is at fence 1. Both sample gen 1.
	if _, ok := r.GetOnTimeline(tA, id); !ok {
		t.Fatal("GetOnTimeline(tA) failed")
	}
	r.RetireOnTimeline(tA, id, 1000)
	if _, ok := r.GetOnTimeline(tB, id); !ok {
		t.Fatal("GetOnTimeline(tB) failed")
	}
	r.RetireOnTimeline(tB, id, 1)

	// Producer replaces gen 1 with gen 2.
	h2, ok := r.Update(h1, ExternalTextureDesc{
		Kind:      ExternalHandleIOSurface,
		Width:     64,
		Height:    64,
		Format:    TexFormatBGRA8Premul,
		OnRelease: func() { rel2.Add(1) },
	})
	if !ok {
		t.Fatal("Update failed")
	}

	// Renderer A completing fence 1000 MUST NOT release gen 1 while Renderer B's fence 1 is still pending!
	r.CompleteTimeline(tA, 1000)
	for range 5 {
		r.AdvanceFrame()
	}
	if rel1.Load() != 0 {
		t.Fatalf("GFX-01 UAF: gen 1 released when only tA completed fence 1000 while tB fence 1 pending")
	}

	// Renderer B completes fence 1 -> gen 1 releases cleanly.
	r.CompleteTimeline(tB, 1)
	if rel1.Load() != 1 {
		t.Fatalf("expected gen 1 released once both tA(1000) and tB(1) completed, got %d", rel1.Load())
	}

	// Now only Renderer B binds gen 2; UnregisterTimeline(tB) must unblock release without stalling on tA.
	if _, ok := r.GetOnTimeline(tB, id); !ok {
		t.Fatal("GetOnTimeline(tB, gen2) failed")
	}
	r.RetireOnTimeline(tB, id, 2)
	if !r.DeleteHandle(h2) {
		t.Fatal("DeleteHandle(h2) failed")
	}
	if rel2.Load() != 0 {
		t.Fatalf("gen 2 released before tB completed or unregistered")
	}
	r.UnregisterTimeline(tB)
	if rel2.Load() != 1 {
		t.Fatalf("expected gen 2 released after UnregisterTimeline(tB), got %d", rel2.Load())
	}
	r.UnregisterTimeline(tA)
}

func TestTextureRegistryMultiTimelineAndReentrantFlushRace(t *testing.T) {
	t.Parallel()
	r := NewTextureRegistry()
	defer r.Close()

	tA := r.RegisterTimeline()
	tB := r.RegisterTimeline()
	defer r.UnregisterTimeline(tA)
	defer r.UnregisterTimeline(tB)

	var releases atomic.Int64
	var reentrantRan atomic.Bool
	h, ok := r.Register(ExternalTextureDesc{
		Kind: ExternalHandleIOSurface, Width: 16, Height: 16, Format: TexFormatBGRA8Premul,
		OnRelease: func() {
			releases.Add(1)
			if reentrantRan.CompareAndSwap(false, true) {
				// Re-entrant FlushRetired / AdvanceFrame inside OnRelease must not deadlock or race.
				r.FlushRetired()
				r.AdvanceFrame()
			}
		},
	})
	if !ok {
		t.Fatal("Register failed")
	}
	id := TextureID(h)

	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		cur := h
		for range 80 {
			next, ok := r.Update(cur, ExternalTextureDesc{
				Kind: ExternalHandleIOSurface, Width: 16, Height: 16, Format: TexFormatBGRA8Premul,
				OnRelease: func() { releases.Add(1) },
			})
			if ok {
				cur = next
			}
		}
	}()
	go func() {
		defer wg.Done()
		for f := uint64(1); f <= 100; f++ {
			_, _ = r.GetOnTimeline(tA, id)
			r.RetireOnTimeline(tA, id, 1000+f)
			r.CompleteTimeline(tA, 1000+f-1)
		}
		r.CompleteTimeline(tA, 1100)
	}()
	go func() {
		defer wg.Done()
		for f := uint64(1); f <= 100; f++ {
			_, _ = r.GetOnTimeline(tB, id)
			r.RetireOnTimeline(tB, id, f)
			r.CompleteTimeline(tB, f-1)
		}
		r.CompleteTimeline(tB, 100)
	}()
	go func() {
		defer wg.Done()
		for range 120 {
			r.FlushRetired()
			r.AdvanceFrame()
		}
	}()
	wg.Wait()
	r.Close()
	if got := releases.Load(); got != 81 {
		t.Fatalf("expected all 81 OnRelease callbacks invoked, got %d", got)
	}
}
