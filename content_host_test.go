package etch

import (
	"image"
	"slices"
	"testing"
	"time"

	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/mock"
	"ekesti.dev/etch/internal/rt/pacing"
)

type hostTestContent struct {
	conn      *content.Conn
	onEvent   func(driver.SurfaceEvent) driver.EventOutcome
	onChanged func()
}

func (c *hostTestContent) AttachContent(conn *content.Conn) {
	c.conn = conn
	conn.Event = func(ev driver.SurfaceEvent) driver.EventOutcome {
		if c.onEvent != nil {
			return c.onEvent(ev)
		}
		return driver.OutcomeIgnored
	}
	conn.Changed = func() {
		if c.onChanged != nil {
			c.onChanged()
		}
	}
}

// TestRenderHostLatencyFirstPacing verifies cold-wake FrameImmediate, continuous
// 120Hz FramePaced, post-idle FrameImmediate, and monotonic SurfaceFrame timing
// metadata over fake.Surface's virtual clock.
func TestRenderHostLatencyFirstPacing(t *testing.T) {
	const period = time.Second / 120
	pacer := pacing.NewPacer(pacing.Config{RefreshPeriod: period})
	var frames []driver.SurfaceEvent

	ct := &hostTestContent{
		onEvent: func(ev driver.SurfaceEvent) driver.EventOutcome {
			if ev.Kind == driver.SurfaceFrame {
				pacer.BeginFrame(ev.Timestamp, ev.RefreshPeriod)
				frames = append(frames, ev)
				pacer.EndFrame(ev.Timestamp + time.Millisecond)
				return driver.OutcomeHandled
			}
			return driver.OutcomeIgnored
		},
	}

	_, fw := testWindow(t, WindowOptions{Hidden: true, Content: Content{attach: ct.AttachContent}})
	fs := fw.FakeSurface()

	onMain(func() {
		if ct.conn == nil || ct.conn.Host == nil {
			t.Fatal("Conn.Host was not wired on AttachContent")
		}
		fs.SetRefreshRate(120)

		// 1. Cold wake at t=100ms -> FrameImmediate (zero-wait delivery).
		t1 := fs.Advance(100 * time.Millisecond)
		u1 := pacer.Request(t1)
		if u1 != driver.FrameImmediate {
			t.Fatalf("cold wake urgency = %v, want FrameImmediate", u1)
		}
		ct.conn.Host.RequestFrame(u1)
		if !fs.StepFrame(0) {
			t.Fatal("StepFrame(0) did not dispatch cold-wake frame")
		}

		// 2. Continuous frame #2 at +8.33ms (120Hz) -> FramePaced.
		u2 := pacer.Request(fs.Clock())
		if u2 != driver.FramePaced {
			t.Fatalf("continuous frame #2 urgency = %v, want FramePaced", u2)
		}
		ct.conn.Host.RequestFrame(u2)
		if !fs.StepFrame(period) {
			t.Fatal("StepFrame(period) did not dispatch paced frame")
		}

		// 3. After 30ms idle gap -> FrameImmediate again.
		t3 := fs.Advance(30 * time.Millisecond)
		u3 := pacer.Request(t3)
		if u3 != driver.FrameImmediate {
			t.Fatalf("post-idle urgency = %v, want FrameImmediate", u3)
		}
		ct.conn.Host.RequestFrame(u3)
		if !fs.StepFrame(0) {
			t.Fatal("StepFrame(0) did not dispatch post-idle frame")
		}

		// Exercise host metadata helpers as well.
		ct.conn.Host.SetOpaque(true)
		ct.conn.Host.SetBackground(driver.Color{R: 12, G: 34, B: 56, A: 255})
		ct.conn.Host.FirstFrame()
		fs.SetWideGamut(true)
		fs.SetShowsMaterial(true)
		if !ct.conn.Host.Caps().Has(driver.CapWideGamut | driver.CapVibrancy | driver.CapCompositorTree | driver.CapNativeDamage | driver.CapFrameRateControl) {
			t.Errorf("unexpected Caps bitmask: %#x", ct.conn.Host.Caps())
		}
	})

	wantUrgencies := []driver.FrameUrgency{
		driver.FrameImmediate,
		driver.FramePaced,
		driver.FrameImmediate,
	}
	if got := fs.UrgencyHistory(); !slices.Equal(got, wantUrgencies) {
		t.Fatalf("UrgencyHistory() = %v, want %v", got, wantUrgencies)
	}
	if fs.LastUrgency() != driver.FrameImmediate {
		t.Errorf("LastUrgency() = %v, want FrameImmediate", fs.LastUrgency())
	}
	if !fs.Opaque() || fs.FirstFrames() != 1 || fs.Background() != (driver.Color{R: 12, G: 34, B: 56, A: 255}) {
		t.Errorf("unexpected host metadata: opaque=%v firstFrames=%d bg=%+v", fs.Opaque(), fs.FirstFrames(), fs.Background())
	}

	onMain(func() {
		if len(frames) != 3 {
			t.Fatalf("got %d SurfaceFrames, want 3", len(frames))
		}
		wantPaced := []bool{false, true, false}
		wantTimestamps := []time.Duration{
			100 * time.Millisecond,
			100*time.Millisecond + period,
			100*time.Millisecond + period + 30*time.Millisecond,
		}
		for i, ev := range frames {
			if ev.Paced != wantPaced[i] {
				t.Errorf("frame[%d].Paced = %v, want %v", i, ev.Paced, wantPaced[i])
			}
			if ev.Timestamp != wantTimestamps[i] {
				t.Errorf("frame[%d].Timestamp = %v, want %v", i, ev.Timestamp, wantTimestamps[i])
			}
			if ev.RefreshPeriod != period {
				t.Errorf("frame[%d].RefreshPeriod = %v, want %v", i, ev.RefreshPeriod, period)
			}
			if ev.TargetPresent != ev.Timestamp+ev.RefreshPeriod {
				t.Errorf("frame[%d].TargetPresent = %v, want %v", i, ev.TargetPresent, ev.Timestamp+ev.RefreshPeriod)
			}
			if i > 0 && ev.Timestamp <= frames[i-1].Timestamp {
				t.Errorf("non-monotonic timestamp: frame[%d]=%v <= frame[%d]=%v", i, ev.Timestamp, i-1, frames[i-1].Timestamp)
			}
		}
		if pacer.Frames() != 3 || pacer.ColdWakes() != 2 {
			t.Errorf("pacer Frames=%d ColdWakes=%d, want 3 and 2", pacer.Frames(), pacer.ColdWakes())
		}

		// Verify FrameNow dispatches an immediate frame at the current virtual clock.
		fs.Advance(2 * time.Millisecond)
		ct.conn.Host.FrameNow()
		if len(frames) != 4 {
			t.Fatalf("after FrameNow: got %d frames, want 4", len(frames))
		}
		if last := frames[3]; last.Paced || last.Timestamp != fs.Clock() {
			t.Errorf("FrameNow event = %+v, want Paced=false Timestamp=%v", last, fs.Clock())
		}
	})
}

// TestRenderHostResidencyLifecycle drives pacing.Residency over the virtual
// clock through Active -> Tier1A -> Tier1B -> input wake -> Hidden -> LowMemory
// and verifies fake.Surface.ResidencyHistory() records the exact sequence.
func TestRenderHostResidencyLifecycle(t *testing.T) {
	res := pacing.NewResidency(pacing.ResidencyConfig{})
	var ct *hostTestContent
	var fs *fakeSurfaceHandle

	ct = &hostTestContent{
		onEvent: func(ev driver.SurfaceEvent) driver.EventOutcome {
			now := fs.clock()
			switch ev.Kind {
			case driver.PointerDown, driver.KeyPressed:
				tier, _, _ := res.MarkActive(now)
				ct.conn.Host.SetResidency(tier)
				return driver.OutcomeHandled
			case driver.SurfaceHidden:
				tier, _, _ := res.SetHidden(true, now)
				ct.conn.Host.SetResidency(tier)
				return driver.OutcomeHandled
			case driver.SurfaceShown:
				tier, _, _ := res.SetHidden(false, now)
				ct.conn.Host.SetResidency(tier)
				return driver.OutcomeHandled
			case driver.SurfaceLowMemory:
				tier, _, _ := res.SetLowMemory(true, now)
				ct.conn.Host.SetResidency(tier)
				return driver.OutcomeHandled
			}
			return driver.OutcomeIgnored
		},
	}

	_, fw := testWindow(t, WindowOptions{Hidden: true, Content: Content{attach: ct.AttachContent}})
	surf := fw.FakeSurface()
	fs = &fakeSurfaceHandle{clock: surf.Clock}

	onMain(func() {
		// Initial Active at t=0.
		tier, next, _ := res.MarkActive(surf.Clock())
		if tier != driver.ResidencyActive || next != 2500*time.Millisecond {
			t.Fatalf("initial MarkActive = (%v, %v), want (ResidencyActive, 2.5s)", tier, next)
		}
		ct.conn.Host.SetResidency(tier)

		// +2.5s -> Tier1A.
		surf.Advance(2500 * time.Millisecond)
		tier, next, changed := res.Eval(surf.Clock())
		if tier != driver.ResidencyTier1A || !changed || next != 17500*time.Millisecond {
			t.Fatalf("at +2.5s: Eval = (%v, %v, %v), want (ResidencyTier1A, 17.5s, true)", tier, next, changed)
		}
		ct.conn.Host.SetResidency(tier)

		// +20s total idle (advance remaining 17.5s) -> Tier1B with nextCheck == 0.
		surf.Advance(next)
		tier, next, changed = res.Eval(surf.Clock())
		if tier != driver.ResidencyTier1B || !changed || next != 0 {
			t.Fatalf("at +20s: Eval = (%v, %v, %v), want (ResidencyTier1B, 0, true)", tier, next, changed)
		}
		ct.conn.Host.SetResidency(tier)

		// Input wake returns to Active immediately.
		surf.Advance(time.Second)
		if !surf.Send(driver.SurfaceEvent{Kind: driver.PointerDown, X: 24, Y: 24}).Consumed() {
			t.Fatal("PointerDown not handled")
		}
		if res.Tier() != driver.ResidencyActive {
			t.Fatalf("after input wake: tier = %v, want ResidencyActive", res.Tier())
		}

		// Occluded -> 500ms grace -> ResidencyHidden.
		surf.SetOccluded(true)
		if !ct.conn.Host.Occluded() {
			t.Fatal("Host.Occluded() = false after SetOccluded(true)")
		}
		surf.Send(driver.SurfaceEvent{Kind: driver.SurfaceHidden})
		if tier, next, changed := res.Eval(surf.Clock()); tier != driver.ResidencyActive || changed || next != 500*time.Millisecond {
			t.Fatalf("immediately after hidden: Eval = (%v, %v, %v), want (ResidencyActive, 500ms, false)", tier, next, changed)
		}
		surf.Advance(500 * time.Millisecond)
		tier, next, changed = res.Eval(surf.Clock())
		if tier != driver.ResidencyHidden || !changed || next != 0 {
			t.Fatalf("at occluded +500ms: Eval = (%v, %v, %v), want (ResidencyHidden, 0, true)", tier, next, changed)
		}
		ct.conn.Host.SetResidency(tier)

		// LowMemory transitions immediately regardless of grace timers.
		surf.Send(driver.SurfaceEvent{Kind: driver.SurfaceLowMemory})
		if res.Tier() != driver.ResidencyLowMemory {
			t.Fatalf("after SurfaceLowMemory: tier = %v, want ResidencyLowMemory", res.Tier())
		}
	})

	wantHistory := []driver.ResidencyTier{
		driver.ResidencyActive,
		driver.ResidencyTier1A,
		driver.ResidencyTier1B,
		driver.ResidencyActive,
		driver.ResidencyHidden,
		driver.ResidencyLowMemory,
	}
	if got := surf.ResidencyHistory(); !slices.Equal(got, wantHistory) {
		t.Fatalf("ResidencyHistory() = %v, want %v", got, wantHistory)
	}
	if surf.Residency() != driver.ResidencyLowMemory {
		t.Errorf("Residency() = %v, want ResidencyLowMemory", surf.Residency())
	}
}

type fakeSurfaceHandle struct {
	clock func() time.Duration
}

// TestRenderHostCompositorTreeSync verifies Conn.SyncCompositor updates on
// change, skips unchanged frames with zero allocations, and cleanly signals
// GPU fallback when compositor promotion is rejected.
func TestRenderHostCompositorTreeSync(t *testing.T) {
	ct := &hostTestContent{}
	_, fw := testWindow(t, WindowOptions{Hidden: true, Content: Content{attach: ct.AttachContent}})
	fs := fw.FakeSurface()

	initial := []driver.CompositorLayer{
		{
			ID:         1,
			Kind:       driver.CompositorVibrancy,
			Flags:      driver.CompositorFlagRounded,
			ZOrder:     0,
			Opacity:    1,
			ClipRadius: 12,
			Material:   1,
			Rect:       driver.RectF{X: 0, Y: 0, W: 240, H: 600},
		},
		{
			ID:      2,
			Kind:    driver.CompositorIdleAnim,
			ZOrder:  1,
			Opacity: 0.9,
			Rect:    driver.RectF{X: 300, Y: 80, W: 2, H: 18},
		},
	}

	mutated := slices.Clone(initial)
	mutated[1].Rect.X = 312

	onMain(func() {
		if ct.conn == nil || ct.conn.SyncCompositor == nil {
			t.Fatal("Conn.SyncCompositor was not wired on AttachContent")
		}

		// Initial sync increments CompositorSyncs() to 1 and stores layers.
		if !ct.conn.SyncCompositor(initial) {
			t.Fatal("initial SyncCompositor returned false, want true")
		}
		if got := fs.CompositorSyncs(); got != 1 {
			t.Fatalf("after initial sync: CompositorSyncs() = %d, want 1", got)
		}
		if got := fs.CompositorLayers(); !driver.CompositorLayersEqual(got, initial) {
			t.Fatalf("stored layers = %+v, want %+v", got, initial)
		}

		// Repeated identical sync does NOT increment CompositorSyncs() and allocates 0 bytes.
		allocs := testing.AllocsPerRun(50, func() {
			if !ct.conn.SyncCompositor(initial) {
				t.Fatal("unchanged SyncCompositor returned false")
			}
		})
		if got := fs.CompositorSyncs(); got != 1 {
			t.Fatalf("after identical sync: CompositorSyncs() = %d, want 1", got)
		}
		if allocs != 0 {
			t.Errorf("unchanged SyncCompositor allocs = %v, want 0", allocs)
		}

		// Mutated layer updates stored state and increments CompositorSyncs() to 2.
		if !ct.conn.SyncCompositor(mutated) {
			t.Fatal("mutated SyncCompositor returned false, want true")
		}
		if got := fs.CompositorSyncs(); got != 2 {
			t.Fatalf("after mutated sync: CompositorSyncs() = %d, want 2", got)
		}
		if got := fs.CompositorLayers(); !driver.CompositorLayersEqual(got, mutated) {
			t.Fatalf("updated layers = %+v, want %+v", got, mutated)
		}

		// Disabling compositor acceptance returns false for clean GPU fallback.
		fs.SetCompositorAccept(false)
		if ct.conn.SyncCompositor(initial) {
			t.Fatal("SyncCompositor returned true when acceptance disabled, want false")
		}
		if got := fs.CompositorSyncs(); got != 2 {
			t.Fatalf("rejected sync incremented CompositorSyncs() to %d, want 2", got)
		}

		// Exercise DamageHost through Host assertion.
		dh, ok := ct.conn.Host.(driver.DamageHost)
		if !ok {
			t.Fatal("fake.Surface does not implement platform.DamageHost")
		}
		pix := make([]byte, 4*4*4)
		dmg := []image.Rectangle{image.Rect(1, 1, 3, 3)}
		dh.PresentDamage(pix, 16, 4, 4, dmg)
		if fs.DamageCalls() != 1 || !slices.Equal(fs.LastDamage(), dmg) {
			t.Errorf("DamageCalls=%d LastDamage=%v, want 1 and %v", fs.DamageCalls(), fs.LastDamage(), dmg)
		}
	})
}

func TestMemoryWarningFanOutAndWindowHostEnv(t *testing.T) {
	var lowMemCount int
	var envMasks []content.EnvMask
	var gotEnv content.Env
	ct := &hostTestContent{
		onEvent: func(ev driver.SurfaceEvent) driver.EventOutcome {
			if ev.Kind == driver.SurfaceLowMemory {
				lowMemCount++
				return driver.OutcomeHandled
			}
			return driver.OutcomeIgnored
		},
	}
	w, fw := testWindow(t, WindowOptions{Hidden: true, HideWindowButtons: true, Content: Content{attach: ct.AttachContent}})
	w.Update(nil) // nil fn guard must not panic or post
	fs := fw.FakeSurface()

	// Non-content surface window still receives direct ResidencyLowMemory from MemoryWarning.
	wRaw, fwRaw := testWindow(t, WindowOptions{Hidden: true, Content: Content{attach: (&hostTestContent{}).AttachContent}})
	wRaw.content = false
	fsRaw := fwRaw.FakeSurface()

	onMain(func() {
		ct.conn.EnvChanged = func(env content.Env, mask content.EnvMask) {
			gotEnv = env
			envMasks = append(envMasks, mask)
		}
		if !ct.conn.Env.HideWindowButtons {
			t.Fatal("Env.HideWindowButtons = false, want true")
		}
		if ct.conn.Window == nil || ct.conn.Window.ID() != w.ID() {
			t.Fatalf("Conn.Window ID mismatch")
		}
		ct.conn.Window.MinSize(100, 80)
		ct.conn.Window.MaxSize(800, 600)
		fs.Send(driver.SurfaceEvent{Kind: driver.AccessibilityOn})
		if !gotEnv.AccessibilityOn || !slices.Contains(envMasks, content.EnvAccessibility) {
			t.Fatalf("AccessibilityOn did not push EnvAccessibility: env=%+v masks=%v", gotEnv, envMasks)
		}
		appHandler{}.MemoryWarning()
	})

	if lowMemCount != 1 {
		t.Fatalf("SurfaceLowMemory fan-out count = %d, want 1", lowMemCount)
	}
	if fs.Residency() != driver.ResidencyActive {
		t.Fatalf("content FakeSurface Residency after MemoryWarning = %v, want ResidencyActive (no direct bypass)", fs.Residency())
	}
	if fsRaw.Residency() != driver.ResidencyLowMemory {
		t.Fatalf("non-content FakeSurface Residency after MemoryWarning = %v, want ResidencyLowMemory", fsRaw.Residency())
	}

	// Conn.MarkDirty(DirtyParam) preserves narrow scope; Window.Invalidate marks DirtyTree.
	changedCalls := 0
	onMain(func() {
		ct.conn.DrainDirty()
		ct.onChanged = func() { changedCalls++ }
	})
	ct.conn.MarkDirty(content.DirtyParam)
	if got := ct.conn.DrainDirty(); got != content.DirtyParam {
		t.Fatalf("Conn.MarkDirty(DirtyParam) = %v, want only DirtyParam", got)
	}
	w.Invalidate()
	onMain(func() {})
	if changedCalls != 1 {
		t.Fatalf("expected Changed callback once, got %d", changedCalls)
	}
	if got := ct.conn.DrainDirty(); got != content.DirtyTree {
		t.Fatalf("Window.Invalidate() dirty scope = %v, want DirtyTree", got)
	}
}

func TestContentFlyoutExtendedSpecAndSetAnchor(t *testing.T) {
	parentCt := &hostTestContent{}
	_, parentWin := testWindow(t, WindowOptions{Hidden: true, Content: Content{attach: parentCt.AttachContent}})

	var fly content.Flyout
	flyCt := &hostTestContent{}
	onMain(func() {
		fly = parentCt.conn.Flyout(content.FlyoutSpec{
			Anchor:    [4]float64{10, 20, 40, 24},
			Side:      uint8(AnchorBottom),
			Align:     uint8(AnchorStart),
			Focusable: false,
			Shadow:    false,
			MinWidth:  120,
			MinHeight: 40,
			MaxWidth:  300,
			MaxHeight: 200,
		}, flyCt)
		fly.SetAnchor([4]float64{30, 40, 50, 28})
		fly.Show(false)
		fly.Close()
	})
	_ = parentWin
	if fly == nil || flyCt.conn == nil {
		t.Fatal("expected content Flyout to attach content")
	}
	if parentCt.conn.Escape != nil {
		t.Fatal("normal window Conn.Escape should be nil so unhandled Escape returns OutcomeIgnored")
	}
	if flyCt.conn.Escape == nil {
		t.Fatal("flyout window Conn.Escape should be wired")
	}
}

func TestContentFlyoutSetAnchorFitsPendingInvalidationAtomically(t *testing.T) {
	parentCt := &hostTestContent{}
	_, _ = testWindow(t, WindowOptions{Hidden: true, Content: Content{attach: parentCt.AttachContent}})

	curW, curH := 140.0, 60.0
	changedCalls := 0
	fitCalls := 0
	flyCt := &hostTestContent{}
	var fly content.Flyout
	var flyWin *Window
	var moves []Rectangle

	onMain(func() {
		fly = parentCt.conn.Flyout(content.FlyoutSpec{
			Anchor: [4]float64{10, 20, 120, 24},
			Side:   uint8(AnchorRight),
			Align:  uint8(AnchorStart),
		}, flyCt)
		flyCt.conn.Changed = func() { changedCalls++ }
		flyCt.conn.Fit = func() bool {
			fitCalls++
			flyCt.conn.ContentSize(curW, curH)
			return true
		}
		flyWin = fly.(*flyoutOfContent).w
		fly.Show(false)
		flyWin.OnMove(func() {
			x, y := flyWin.Position()
			w, h := flyWin.Size()
			moves = append(moves, Rectangle{X: x, Y: y, Width: w, Height: h})
		})

		// Switch to a larger submenu: Invalidate() followed by SetAnchor() must
		// fit the new size and place the flyout once at the new anchor + new size.
		curW, curH = 220, 180
		fly.Invalidate()
		fly.SetAnchor([4]float64{10, 68, 120, 24})
	})
	// Drain any coalesced PostOnMain callbacks from Invalidate/fitNative to verify no duplicate moves.
	onMain(func() {})
	onMain(func() { fly.Close() })

	if changedCalls != 1 {
		t.Fatalf("Changed calls = %d, want 1", changedCalls)
	}
	if fitCalls != 2 { // once in Show(fitBeforeShow), once in SetAnchor(fitAndPlaceFlyout)
		t.Fatalf("Fit calls = %d, want 2", fitCalls)
	}
	if len(moves) != 1 {
		t.Fatalf("expected exactly 1 PlaceFlyout move on Invalidate+SetAnchor, got %d (%+v)", len(moves), moves)
	}
	if moves[0].Width != 220 || moves[0].Height != 180 {
		t.Fatalf("expected atomic new size 220x180, got %+v", moves[0])
	}
}

func TestFlyoutOptionsUnifiedSideAlignCallbacks(t *testing.T) {
	parent, _ := testWindow(t, WindowOptions{Hidden: true})
	var beforeCalls, closedCalls int
	allow := false
	// Verify OnBeforeClose and OnClosed are already registered before
	// App.OnWindowCreated runs (SHELL-14: zero post-show callback race).
	var createdTriggeredClose bool
	offCreated := App.OnWindowCreated(func(w *Window) {
		if w.IsFlyout() && !createdTriggeredClose {
			createdTriggeredClose = true
			w.Close()
		}
	})
	defer offCreated()

	fl, err := NewFlyout(FlyoutOptions{
		Parent:       parent,
		Side:         AnchorRight,
		Align:        AnchorEnd,
		Focusable:    true,
		Shadow:       true,
		CornerRadius: 12,
		Hidden:       true,
		OnBeforeClose: func() bool {
			beforeCalls++
			return allow
		},
		OnClosed: func() {
			closedCalls++
		},
	})
	if err != nil {
		t.Fatalf("NewFlyout: %v", err)
	}
	if fl.flyout.Side != driver.SideRight || fl.flyout.Align != driver.AlignEnd || !fl.flyout.Focusable {
		t.Fatalf("driver.Flyout = %+v, want SideRight/AlignEnd/Focusable=true", fl.flyout)
	}
	if fl.cornerRadius != 12 {
		t.Fatalf("flyout cornerRadius = %d, want 12", fl.cornerRadius)
	}
	if fw := onMainValue(func() *mock.Window { mw, _ := fl.native.(*mock.Window); return mw }); fw != nil {
		if fw.Opts.CornerRadius != 12 {
			t.Fatalf("driver.WindowOptions.CornerRadius = %d, want 12", fw.Opts.CornerRadius)
		}
	}
	if !createdTriggeredClose || beforeCalls != 1 || closedCalls != 0 || fl.IsDestroyed() {
		t.Fatalf("expected OnBeforeClose veto during OnWindowCreated: created=%v before=%d closed=%d destroyed=%v",
			createdTriggeredClose, beforeCalls, closedCalls, fl.IsDestroyed())
	}
	allow = true
	fl.Close()
	if beforeCalls != 2 || closedCalls != 1 || !fl.IsDestroyed() {
		t.Fatalf("expected OnBeforeClose=true to close and invoke OnClosed: before=%d closed=%d destroyed=%v", beforeCalls, closedCalls, fl.IsDestroyed())
	}
}

// TestOnWindowCreatedHideAndShowInactiveNotOverwritten verifies SHELL-13:
// Hide() or ShowInactive() called from App.OnWindowCreated is not overwritten
// by NewWindow's default Show() / settleShow().
func TestOnWindowCreatedHideAndShowInactiveNotOverwritten(t *testing.T) {
	t.Run("Hide", func(t *testing.T) {
		off := App.OnWindowCreated(func(w *Window) { w.Hide() })
		defer off()
		w, fw := testWindow(t, WindowOptions{Width: 300, Height: 200})
		_ = w
		if onMainValue(func() bool { return fw.IsVisible() }) {
			t.Fatal("window hidden in OnWindowCreated was unexpectedly shown by NewWindow")
		}
	})
	t.Run("ShowInactive", func(t *testing.T) {
		off := App.OnWindowCreated(func(w *Window) { w.ShowInactive() })
		defer off()
		_, fw := testWindow(t, WindowOptions{Width: 300, Height: 200})
		if !onMainValue(func() bool { return fw.IsVisible() }) {
			t.Fatal("window shown inactive in OnWindowCreated is not visible")
		}
		if onMainValue(func() bool { return fw.IsFocused() }) {
			t.Fatal("window shown inactive in OnWindowCreated was unexpectedly focused by Show()")
		}
	})
}

// TestFitWorkAreaUsesAnchorDisplay verifies SHELL-23: fitWorkArea resolves the
// target display from the updated parent anchor rather than stale pre-move
// flyout bounds.
func TestFitWorkAreaUsesAnchorDisplay(t *testing.T) {
	setDisplays(t,
		driver.Display{ID: 1, Primary: true, Bounds: driver.Rect{X: 0, Y: 0, Width: 1440, Height: 900}, WorkArea: driver.Rect{X: 0, Y: 25, Width: 1440, Height: 875}, ScaleFactor: 1},
		driver.Display{ID: 2, Bounds: driver.Rect{X: 1440, Y: 0, Width: 1920, Height: 1080}, WorkArea: driver.Rect{X: 1440, Y: 0, Width: 1920, Height: 1040}, ScaleFactor: 1},
	)

	parent, fp := testWindow(t, WindowOptions{Hidden: true, Position: &Point{X: 100, Y: 100}, Width: 400, Height: 300})
	onMain(func() { fp.SetBounds(driver.Rect{X: 100, Y: 100, Width: 400, Height: 300}) })
	fl, err := NewFlyout(FlyoutOptions{
		Parent:     parent,
		Anchor:     Rectangle{X: 10, Y: 10, Width: 20, Height: 20},
		Width:      120,
		Height:     80,
		FitContent: true,
		Hidden:     true,
	})
	if err != nil {
		t.Fatalf("NewFlyout: %v", err)
	}
	t.Cleanup(func() { fl.Destroy() })

	// Flyout bounds stay on display 1, while parent+anchor move onto display 2.
	onMain(func() {
		fp.SetBounds(driver.Rect{X: 1600, Y: 100, Width: 400, Height: 300})
		fl.flyout.Anchor = driver.Rect{X: 50, Y: 50, Width: 40, Height: 20}
	})
	w, h := onMainValue(func() (r [2]int) {
		r[0], r[1] = fl.fitWorkArea()
		return r
	})[0], onMainValue(func() (r [2]int) {
		r[0], r[1] = fl.fitWorkArea()
		return r
	})[1]
	if w != 1920 || h != 1040 {
		t.Fatalf("fitWorkArea = %dx%d, want display 2 work area 1920x1040", w, h)
	}
}
