package rt

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/internal/rt/hit"
	"ekesti.dev/etch/internal/rt/pacing"
	"ekesti.dev/etch/motion"
)

type syncWakeFrameWaiter struct {
	mockLiveRenderer
	callWakeSync bool
}

func (r *syncWakeFrameWaiter) Ready(wake func()) bool {
	if r.callWakeSync && wake != nil {
		wake()
		return false
	}
	return true
}

func TestSC05RT03ScrollGraceWallTimerAndDiscreteBoundary(t *testing.T) {
	t.Run("discrete_wheel_at_boundary_does_not_stick_motion_active", func(t *testing.T) {
		mr := &mockLiveRenderer{mockRenderer: mockRenderer{bufferAge: 1}}
		surf := NewSurface(mr, 400, 300, 1)
		defer surf.Destroy()
		ms := &mockDriverSurface{}
		surf.AttachConn(&content.Conn{Surface: ms, Post: func(fn func()) { fn() }})

		scrollCh := surf.CreateChannel(ChanScroll, 0)
		surf.ConfigureScroll(scrollCh, motion.ScrollSpec{MinOffset: 0, MaxOffset: 200, ViewportSize: 100})
		testCommitSurface(surf, 1, 1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			enc.AddHit(hit.Region{
				NodeID: 10, Gen: 1, Bounds: geom.RectF{W: 400, H: 300},
				Flags: hit.FlagScrollable, ScrollChY: uint32(scrollCh),
			})
		})
		_, _ = surf.StepFrame(0, 16*time.Millisecond)

		// Discrete mouse wheel upward at top boundary (offset 0, MinOffset 0, WheelOverscroll=false).
		surf.HandleEvent(input.SurfaceEvent{
			Kind: input.PointerScroll, X: 50, Y: 50, DY: -40,
			Precise: false, ScrollPhase: input.ScrollPhaseNone,
		}, 100*time.Millisecond)
		_, _ = surf.StepFrame(16*time.Millisecond, 116*time.Millisecond)
		if surf.MotionActive() {
			t.Fatal("expected discrete wheel at boundary to clear motionActive immediately, got true")
		}
	})

	t.Run("trackpad_grace_uses_unscaled_wall_timer_even_when_paused_or_slowmo", func(t *testing.T) {
		mr := &mockLiveRenderer{mockRenderer: mockRenderer{bufferAge: 1}}
		surf := NewSurface(mr, 400, 300, 1)
		defer surf.Destroy()

		wakeCh := make(chan struct{}, 8)
		ms := &mockDriverSurface{}
		surf.AttachConn(&content.Conn{
			Surface: ms,
			Post: func(fn func()) {
				fn()
				select {
				case wakeCh <- struct{}{}:
				default:
				}
			},
		})
		// Short grace window for fast deterministic test.
		surf.pacerMu.Lock()
		surf.pacer = pacing.NewPacer(pacing.Config{ScrollGestureGrace: 25 * time.Millisecond})
		surf.pacerMu.Unlock()

		// Slow-mo AND paused motion clock must NOT delay or suppress scroll grace expiry!
		surf.SetMotionScale(0.01)
		surf.SetMotionPaused(true)

		testCommitSurface(surf, 1, 1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, nil)
		_, _ = surf.StepFrame(0, 10*time.Millisecond)

		// Drain initial wakes.
		for len(wakeCh) > 0 {
			<-wakeCh
		}

		// Trackpad scroll Began sets grace until 125ms.
		surf.noteScrollFrameWithMomentum(100*time.Millisecond, input.ScrollPhaseBegan, false)
		// StepFrame at 105ms renders while grace is active (20ms remaining) and arms wall timer.
		if rendered, err := surf.StepFrame(5*time.Millisecond, 105*time.Millisecond); err != nil || !rendered {
			t.Fatalf("scroll frame failed: rendered=%v err=%v", rendered, err)
		}
		if !surf.MotionActive() {
			t.Fatal("expected MotionActive true during scroll grace")
		}
		for len(wakeCh) > 0 {
			<-wakeCh
		}

		// Wall timer MUST fire promptly (~21ms, NOT 21ms/0.01 = 2.1s and NOT suppressed by motionPaused).
		select {
		case <-wakeCh:
		case <-time.After(300 * time.Millisecond):
			t.Fatal("timed out waiting for unscaled wall-clock scroll grace expiry wake")
		}

		framesBefore := surf.FramesRendered
		// Cleanup StepFrame past grace deadline hits idle-skip (0 GPU renders) and clears motionActive.
		rendered, err := surf.StepFrame(25*time.Millisecond, 130*time.Millisecond)
		if err != nil || rendered {
			t.Fatalf("expected idle-skip cleanup tick, got rendered=%v err=%v", rendered, err)
		}
		if surf.FramesRendered != framesBefore {
			t.Fatalf("expected 0 GPU renders on grace cleanup tick, frames %d -> %d", framesBefore, surf.FramesRendered)
		}
		if surf.MotionActive() {
			t.Fatal("expected MotionActive false after grace cleanup tick")
		}
	})
}

func TestSC05RT04LowMemoryRecoveryViaMemoryNormalAndVisibleRender(t *testing.T) {
	rec := &residencyRecorder{ch: make(chan gpu.ResidencyTier, 16)}
	ms := &mockDriverSurface{}
	surf := NewSurface(rec, 400, 300, 1)
	surf.AttachConn(&content.Conn{Surface: ms, Post: func(fn func()) { fn() }})
	defer surf.Destroy()

	surf.SetResidencyConfig(pacing.ResidencyConfig{
		HiddenDelay: 10 * time.Millisecond,
		Tier1ADelay: 30 * time.Millisecond,
		Tier1BDelay: 80 * time.Millisecond,
	})
	testCommitSurface(surf, 1, 1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, nil)

	// 1. SurfaceLowMemory -> ResidencyLowMemory on both GPU renderer and RenderHost.
	surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceLowMemory}, 100*time.Millisecond)
	waitForResidencyTier(t, rec.ch, gpu.ResidencyLowMemory, 200*time.Millisecond)
	ms.mu.Lock()
	hostTier := ms.lastResidency
	ms.mu.Unlock()
	if hostTier != driver.ResidencyLowMemory {
		t.Fatalf("host residency after SurfaceLowMemory = %v, want ResidencyLowMemory", hostTier)
	}

	// 2. Hidden window receiving SurfaceMemoryNormal recovers to ResidencyHidden (not falsely Active).
	surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceHidden}, 110*time.Millisecond)
	surf.HandleEvent(input.SurfaceEvent{Kind: driver.SurfaceMemoryNormal}, 130*time.Millisecond)
	waitForResidencyTier(t, rec.ch, gpu.ResidencyHidden, 200*time.Millisecond)
	ms.mu.Lock()
	hostTier = ms.lastResidency
	ms.mu.Unlock()
	if hostTier != driver.ResidencyHidden {
		t.Fatalf("hidden host residency after SurfaceMemoryNormal = %v, want ResidencyHidden", hostTier)
	}

	// 3. Visible window recovers from SurfaceLowMemory on visible render completion (StepFrame),
	//    re-enabling Tier1A idle trimming AND allowing subsequent SurfaceLowMemory warnings to fire!
	surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceShown}, 200*time.Millisecond)
	waitForResidencyTier(t, rec.ch, gpu.ResidencyActive, 200*time.Millisecond)

	surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceLowMemory}, 210*time.Millisecond)
	waitForResidencyTier(t, rec.ch, gpu.ResidencyLowMemory, 200*time.Millisecond)

	// Mark dirty and render a visible frame.
	surf.dirtyRender = true
	if rendered, err := surf.StepFrame(16*time.Millisecond, 226*time.Millisecond); err != nil || !rendered {
		t.Fatalf("visible render after LowMemory failed: rendered=%v err=%v", rendered, err)
	}
	waitForResidencyTier(t, rec.ch, gpu.ResidencyActive, 200*time.Millisecond)
	ms.mu.Lock()
	hostTier = ms.lastResidency
	ms.mu.Unlock()
	if hostTier != driver.ResidencyActive {
		t.Fatalf("visible host residency after render recovery = %v, want ResidencyActive", hostTier)
	}

	// Idle timer MUST have been re-armed and reach Tier1A.
	waitForResidencyTier(t, rec.ch, gpu.ResidencyTier1A, 400*time.Millisecond)

	// Subsequent SurfaceLowMemory warning MUST NOT be silently dropped!
	surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceLowMemory}, 350*time.Millisecond)
	waitForResidencyTier(t, rec.ch, gpu.ResidencyLowMemory, 200*time.Millisecond)
}

func TestSC05RT17RendererConcurrencySyncWakeAndCoalescedTimerMT25(t *testing.T) {
	t.Run("sync_ready_wake_does_not_deadlock_rendererMu", func(t *testing.T) {
		r := &syncWakeFrameWaiter{
			mockLiveRenderer: mockLiveRenderer{mockRenderer: mockRenderer{bufferAge: 1}},
			callWakeSync:     true,
		}
		surf := NewSurface(r, 200, 200, 1)
		defer surf.Destroy()
		woken := false
		surf.AttachConn(&content.Conn{Surface: &mockDriverSurface{}})
		surf.SetWakeFunc(func() {
			// Re-entering Surface method that acquires rendererMu must not deadlock.
			_ = surf.Renderer()
			woken = true
		})
		surf.dirtyRender = true
		if surf.ReadyForPacedFrame() {
			t.Fatal("expected ReadyForPacedFrame false when waiter defers")
		}
		if !woken {
			t.Fatal("expected synchronous wake callback from FrameWaiter.Ready to fire after rendererMu unlock")
		}
	})

	t.Run("mt25_coalesced_residency_post_preserves_newer_timer_and_handles_fast_t2", func(t *testing.T) {
		rec := &residencyRecorder{ch: make(chan gpu.ResidencyTier, 16)}
		surf := NewSurface(rec, 200, 200, 1)
		defer surf.Destroy()

		var postMu sync.Mutex
		var posted []func()
		surf.AttachConn(&content.Conn{
			Surface: &mockDriverSurface{},
			Post: func(fn func()) {
				postMu.Lock()
				posted = append(posted, fn)
				postMu.Unlock()
			},
		})
		surf.SetResidencyConfig(pacing.ResidencyConfig{HiddenDelay: 20 * time.Millisecond})

		// Case 1: T1 fires (gen=1, posted); before T1's post executes, main arms T2 (gen=2, +200ms).
		// Running T1's post early MUST leave T2 armed (not wipe residencyArmed/residencyTimer).
		surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceHidden}, 0)
		deadline := time.Now().Add(300 * time.Millisecond)
		for time.Now().Before(deadline) {
			postMu.Lock()
			n := len(posted)
			postMu.Unlock()
			if n > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		postMu.Lock()
		if len(posted) == 0 {
			postMu.Unlock()
			t.Fatal("expected T1 residency post")
		}
		t1Post := posted[0]
		posted = posted[1:]
		postMu.Unlock()

		// Main thread shows and hides again with a longer 200ms HiddenDelay (T2).
		surf.SetResidencyConfig(pacing.ResidencyConfig{HiddenDelay: 200 * time.Millisecond})
		surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceShown}, 50*time.Millisecond)
		surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceHidden}, 60*time.Millisecond)

		// Now execute stale T1 post immediately (well before T2's 200ms deadline).
		t1Post()

		surf.residencyMu.Lock()
		stillArmed := surf.residencyArmed && surf.residencyTimer != nil
		surf.residencyMu.Unlock()
		if !stillArmed {
			t.Fatal("stale T1 coalesced post wiped newer future T2 residency timer")
		}

		// Case 2: T1 fires (gen=1, residencyPosted=true), main arms fast T2 (10ms), T2 fires while
		// residencyPosted is STILL true (coalesced into T1's post!). Running T1's post MUST evaluate T2!
		surf.SetResidencyConfig(pacing.ResidencyConfig{HiddenDelay: 10 * time.Millisecond})
		surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceShown}, 100*time.Millisecond)
		surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceHidden}, 110*time.Millisecond)
		// Wait for T1 post to queue.
		deadline = time.Now().Add(300 * time.Millisecond)
		for time.Now().Before(deadline) {
			postMu.Lock()
			n := len(posted)
			postMu.Unlock()
			if n > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		// Keep T1's post unexecuted so residencyPosted stays true; arm fast T2 (10ms) and wait for T2 to fire!
		surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceShown}, 130*time.Millisecond)
		surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceHidden}, 140*time.Millisecond)
		time.Sleep(35 * time.Millisecond)

		// Drain queued post(s) — T2 MUST transition to ResidencyHidden instead of being dropped!
		postMu.Lock()
		batch := append([]func(){}, posted...)
		posted = nil
		postMu.Unlock()
		for _, fn := range batch {
			fn()
		}
		waitForResidencyTier(t, rec.ch, gpu.ResidencyHidden, 300*time.Millisecond)
	})

	t.Run("race_free_off_thread_residency_vs_render_and_resize", func(t *testing.T) {
		r := &mockLiveRenderer{mockRenderer: mockRenderer{bufferAge: 1}}
		surf := NewSurface(r, 400, 300, 1)
		defer surf.Destroy()
		surf.AttachConn(&content.Conn{Surface: &mockDriverSurface{}}) // Post == nil -> off-thread AfterFunc
		surf.SetResidencyConfig(pacing.ResidencyConfig{
			HiddenDelay: 5 * time.Millisecond,
			Tier1ADelay: 5 * time.Millisecond,
			Tier1BDelay: 10 * time.Millisecond,
		})
		testCommitSurface(surf, 1, 1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, nil)

		var stop atomic.Bool
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceHidden}, time.Millisecond)
				time.Sleep(6 * time.Millisecond)
				surf.HandleEvent(input.SurfaceEvent{Kind: input.SurfaceShown}, 10*time.Millisecond)
			}
		}()

		for i := range 20 {
			surf.Resize(float32(400+i%4), 300, 1)
			_ = surf.ReadyForPacedFrame()
			surf.syncMotionHint(i%2 == 0)
			_, _ = surf.StepFrame(16*time.Millisecond, time.Duration(i+1)*16*time.Millisecond)
		}
		stop.Store(true)
		wg.Wait()
	})
}

func TestScrollGestureSubpixelSmoothnessAndL2WheelPacing(t *testing.T) {
	t.Run("direct_trackpad_scroll_defers_snap_until_ended", func(t *testing.T) {
		mr := &mockLiveRenderer{mockRenderer: mockRenderer{bufferAge: 1}}
		surf := NewSurface(mr, 400, 300, 2)
		defer surf.Destroy()

		scrollCh := surf.CreateChannel(ChanScroll, 0)
		surf.ConfigureScroll(scrollCh, motion.ScrollSpec{MinOffset: 0, MaxOffset: 1000, ViewportSize: 300})
		var scrollXF uint16
		testCommitSurface(surf, 1, 1, 400, 300, 2, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			scrollXF = enc.PushLocalTransform2D(scene.IdentityTransform(), true)
			enc.BindChannel(ChannelBind{
				TargetKind: TargetTransform2D,
				ChannelY:   scrollCh,
				TargetSlot: uint32(scrollXF),
				AxisY:      -1,
				Bounds:     geom.RectF{W: 400, H: 300},
			})
			enc.FillRect(geom.RectF{W: 400, H: 100}, [4]float32{}, [4]float32{1, 1, 1, 1}, 0, scene.KindRect, scene.BucketUnified)
			enc.PopTransform()
			enc.AddHit(hit.Region{
				NodeID: 10, Gen: 1, Bounds: geom.RectF{W: 400, H: 300},
				Flags: hit.FlagScrollable, ScrollChY: uint32(scrollCh),
			})
		})
		_, _ = surf.StepFrame(0, 16*time.Millisecond)

		// Slow direct trackpad scroll by 0.35 DIP (0.70 physical px at scale=2):
		// must stay subpixel (-0.35) while gesture is active, NOT snap to -0.5!
		surf.HandleEvent(input.SurfaceEvent{
			Kind: input.PointerScroll, X: 50, Y: 50, DY: 0.35,
			Precise: true, ScrollPhase: input.ScrollPhaseChanged,
		}, 100*time.Millisecond)
		if _, err := surf.StepFrame(8*time.Millisecond, 108*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		gotActive := surf.WorkScene().Transforms[scrollXF].H[1][3]
		if gotActive > -0.34 || gotActive < -0.36 {
			t.Fatalf("during active trackpad scroll: ty = %v, want unsnapped ~-0.35", gotActive)
		}

		// Finger lift (!Momentum && ScrollPhaseEnded) must bridge smoothly into
		// momentum without a 1-frame snap-then-unsnap flash.
		surf.HandleEvent(input.SurfaceEvent{
			Kind: input.PointerScroll, X: 50, Y: 50, DY: 0,
			Precise: true, Momentum: false, ScrollPhase: input.ScrollPhaseEnded,
		}, 116*time.Millisecond)
		if _, err := surf.StepFrame(8*time.Millisecond, 124*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if gotLift := surf.WorkScene().Transforms[scrollXF].H[1][3]; gotLift > -0.34 || gotLift < -0.36 {
			t.Fatalf("right after finger lift: ty = %v, want unsnapped bridge ~-0.35", gotLift)
		}

		// Slow momentum tail with a 110ms inter-event gap (> 80ms Pacer grace):
		// must stay unsnapped across the gap so text never snaps backwards mid-tail!
		surf.HandleEvent(input.SurfaceEvent{
			Kind: input.PointerScroll, X: 50, Y: 50, DY: 0.25,
			Precise: true, Momentum: true, ScrollPhase: input.ScrollPhaseChanged,
		}, 140*time.Millisecond)
		if _, err := surf.StepFrame(16*time.Millisecond, 156*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		// Step at +95ms (past Pacer's 80ms grace, still inside 300ms momentum snap grace).
		if _, err := surf.StepFrame(95*time.Millisecond, 251*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if gotGap := surf.WorkScene().Transforms[scrollXF].H[1][3]; gotGap > -0.59 || gotGap < -0.61 {
			t.Fatalf("across 95ms momentum tail gap: ty = %v, want unsnapped ~-0.60 (no mid-tail snap jitter)", gotGap)
		}

		// Once momentum genuinely ends (Momentum && ScrollPhaseEnded), RT-18 settle snap
		// quantizes -0.60 -> -0.50 cleanly once.
		surf.HandleEvent(input.SurfaceEvent{
			Kind: input.PointerScroll, X: 50, Y: 50, DY: 0,
			Precise: true, Momentum: true, ScrollPhase: input.ScrollPhaseEnded,
		}, 260*time.Millisecond)
		if _, err := surf.StepFrame(8*time.Millisecond, 268*time.Millisecond); err != nil {
			t.Fatal(err)
		}
		gotSettled := surf.WorkScene().Transforms[scrollXF].H[1][3]
		if gotSettled != -0.5 {
			t.Fatalf("after momentum ScrollPhaseEnded: ty = %v, want snapped -0.5", gotSettled)
		}
	})

	t.Run("l2_phaseless_wheel_keeps_motion_active_paced", func(t *testing.T) {
		mr := &mockLiveRenderer{mockRenderer: mockRenderer{bufferAge: 1}}
		surf := NewSurface(mr, 400, 300, 1)
		defer surf.Destroy()
		ms := &mockDriverSurface{}
		surf.AttachConn(&content.Conn{Surface: ms, Post: func(fn func()) { fn() }})
		testCommitSurface(surf, 1, 1, 400, 300, 1, [4]float32{0, 0, 0, 1}, true, func(enc *Encoder) {
			enc.AddHit(hit.Region{
				NodeID: 20, Gen: 1, Bounds: geom.RectF{W: 400, H: 300},
				Flags: hit.FlagScrollHandler,
			})
		})
		_, _ = surf.StepFrame(0, 16*time.Millisecond)

		surf.HandleEvent(input.SurfaceEvent{
			Kind: input.PointerScroll, X: 50, Y: 50, DY: 12,
			Precise: false, ScrollPhase: input.ScrollPhaseNone,
		}, 100*time.Millisecond)
		if !surf.MotionActive() {
			t.Fatal("expected L2-handled wheel scroll with delta to engage scroll gesture motionActive")
		}
	})
}

var _ = scene.KindRect
