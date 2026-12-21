package ui

import (
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/internal/gpu/software"
	"ekesti.dev/etch/internal/rt"
)

type testDisposer struct{ fn func() }

func (d testDisposer) Dispose() { d.fn() }

func TestPresenceLifecycleZeroRebuildAndCancel(t *testing.T) {
	sr := software.NewRenderer(128, 128, 1)
	defer sr.Destroy()

	show := NewState(false)
	var childBuilds atomic.Int32
	var childMounted atomic.Bool
	var lastExiting atomic.Bool
	var progFloat Channel

	v := newHeadlessView(sr, 128, 128, 1, func(c *Ctx) {
		visible := show.Get(c)
		Box(c).Size(Px(128), Px(128)).Body(func() {
			Presence(c, visible, PresenceSpec{
				Enter: SpringSpec{Stiffness: 400, Damping: 36, Mass: 1},
				Exit:  SpringSpec{Stiffness: 400, Damping: 36, Mass: 1},
			}, func(c *Ctx, ps PresenceState) {
				childBuilds.Add(1)
				progFloat = ps.Progress
				lastExiting.Store(ps.Exiting)
				childMounted.Store(true)
				Use(c, func(d *testDisposer) {
					d.fn = func() { childMounted.Store(false) }
				})
				Box(c).Size(Px(40), Px(40)).Bg(RGBA(1, 0, 0, 1)).Bind().Opacity(ps.Progress)
			})
		})
	}, RootOpts{})
	defer v.Detach()

	now := 16 * time.Millisecond
	if _, err := v.stepFrame(16*time.Millisecond, now); err != nil {
		t.Fatalf("StepFrame init: %v", err)
	}
	if childMounted.Load() || childBuilds.Load() != 0 {
		t.Fatalf("expected unmounted when visible=false, mounted=%v builds=%d", childMounted.Load(), childBuilds.Load())
	}

	// 1. Show -> enters smoothly without L2 rebuilds during animation.
	show.Set(true)
	now += 16 * time.Millisecond
	if _, err := v.stepFrame(16*time.Millisecond, now); err != nil {
		t.Fatalf("StepFrame show: %v", err)
	}
	if !childMounted.Load() || childBuilds.Load() != 1 || lastExiting.Load() {
		t.Fatalf("expected mounted exiting=false builds=1, got mounted=%v exiting=%v builds=%d", childMounted.Load(), lastExiting.Load(), childBuilds.Load())
	}
	enterBuilds := childBuilds.Load()
	for range 25 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	if childBuilds.Load() != enterBuilds {
		t.Fatalf("enter animation caused extra L2 rebuilds: %d -> %d", enterBuilds, childBuilds.Load())
	}
	_ = progFloat

	// 2. Hide -> stays mounted with Exiting=true and 0 L2 rebuilds while spring animates out, then unmounts on settle.
	show.Set(false)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if !childMounted.Load() || !lastExiting.Load() {
		t.Fatalf("expected mounted exiting=true during exit, got mounted=%v exiting=%v", childMounted.Load(), lastExiting.Load())
	}
	exitStartBuilds := childBuilds.Load()
	unmountedOnFrame := -1
	for i := range 90 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
		if !childMounted.Load() {
			unmountedOnFrame = i
			break
		}
	}
	if unmountedOnFrame <= 0 {
		t.Fatalf("expected delayed unmount on settle after animation frames, unmountedOnFrame=%d", unmountedOnFrame)
	}
	if childBuilds.Load() != exitStartBuilds {
		t.Fatalf("exit animation/unmount ran unexpected child rebuilds: %d -> %d", exitStartBuilds, childBuilds.Load())
	}

	// 3. Re-show mid-exit cancels unmount cleanly.
	show.Set(true)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	for range 6 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	show.Set(false)
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	if !lastExiting.Load() || !childMounted.Load() {
		t.Fatalf("expected exit started")
	}
	now += 16 * time.Millisecond
	_, _ = v.stepFrame(16*time.Millisecond, now)
	show.Set(true)
	for range 30 {
		now += 16 * time.Millisecond
		_, _ = v.stepFrame(16*time.Millisecond, now)
	}
	if !childMounted.Load() || lastExiting.Load() {
		t.Fatalf("expected cancel to keep mounted and clear Exiting, mounted=%v exiting=%v", childMounted.Load(), lastExiting.Load())
	}
}

func TestPresenceInstantExit(t *testing.T) {
	sr := software.NewRenderer(64, 64, 1)
	defer sr.Destroy()

	show := NewState(true)
	var mounted atomic.Bool

	v := newHeadlessView(sr, 64, 64, 1, func(c *Ctx) {
		Presence(c, show.Get(c), PresenceSpec{
			Enter: SpringSpec{Instant: true},
			Exit:  SpringSpec{Instant: true},
		}, func(c *Ctx, ps PresenceState) {
			mounted.Store(true)
			Use(c, func(d *testDisposer) {
				d.fn = func() { mounted.Store(false) }
			})
			Box(c).Size(Px(32), Px(32)).Bg(RGBA(0, 1, 0, 1)).Bind().Opacity(ps.Progress)
		})
	}, RootOpts{})
	defer v.Detach()

	_, _ = v.stepFrame(16*time.Millisecond, 16*time.Millisecond)
	if !mounted.Load() {
		t.Fatal("expected initial mount")
	}
	show.Set(false)
	_, _ = v.stepFrame(16*time.Millisecond, 32*time.Millisecond)
	if mounted.Load() {
		t.Fatal("expected instant exit unmount without waiting for settle")
	}
}

func vresolveFloatForTest(c *Ctx, f Channel) (rt.ChannelID, float32, bool) {
	return c.v.resolveFloatChannel(f, c)
}
