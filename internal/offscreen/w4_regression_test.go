package offscreen

import (
	"sync"
	"sync/atomic"
	"testing"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/os/input"
	"ekesti.dev/etch/ui"
)

func TestPROBE08TextureSourceScaleAndConcurrentWatcherUpdates(t *testing.T) {
	t.Parallel()
	reg := gpu.NewTextureRegistry()
	defer reg.Close()

	// Register a 200x100 physical-pixel texture representing a 100x50 DIP 2x Retina export.
	desc := gpu.ExternalTextureDesc{
		Kind:      gpu.ExternalHandleSoftwareBuffer,
		Width:     200,
		Height:    100,
		Format:    gpu.TexFormatRGBA8Premul,
		CPUStride: 200 * 4,
		CPUPixels: make([]byte, 200*100*4),
	}
	h, ok := reg.Register(desc)
	if !ok {
		t.Fatal("Register failed")
	}
	id := gpu.TextureID(h)

	var measuredW, measuredH float64
	ov := NewOffscreenView(func(c *ui.Ctx) {
		Texture(c, h, TextureOpts{
			SourceScale: 2,
			Fit:         ui.ImageFitNone,
		}).OnLayout(func(b, _ geom.RectF) {
			measuredW, measuredH = b.W, b.H
		})
	}, OffscreenViewOptions{
		Backend:   "software",
		Resources: gpu.Resources{Textures: reg},
		Width:     300,
		Height:    200,
		Scale:     1,
	})
	defer ov.Close()
	ov.Render()

	if measuredW != 100 || measuredH != 50 {
		t.Fatalf("Texture with SourceScale=2 laid out as %vx%v DIP, want 100x50 DIP", measuredW, measuredH)
	}

	// Concurrent PutSnapshot + Delete watcher callbacks must never lose version increments under -race.
	ver := ui.NewState[uint64](0)
	var slot textureWatchSlot
	slot.sync(reg, id, ver)
	defer slot.Dispose()

	const workers = 4
	const iters = 25
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := range workers {
		go func(worker int) {
			defer wg.Done()
			for i := range iters {
				if (worker+i)%5 == 0 {
					reg.Delete(id)
				} else {
					reg.PutSnapshot(id, desc)
				}
			}
		}(w)
	}
	wg.Wait()
	if got := ver.Peek(); got == 0 {
		t.Fatal("expected atomic ver.Update increments from concurrent PutSnapshot/Delete")
	}
}

func TestPROBE09SurfaceInputRouterCancelBehindCameraAndCrossTargetHover(t *testing.T) {
	t.Parallel()

	var clicks0, hover0Enters, hover0Leaves, hover1Enters atomic.Int32
	makeView := func(clicks, enters, leaves *atomic.Int32) *OffscreenView {
		ov := NewOffscreenView(func(c *ui.Ctx) {
			ui.Box(c).W(ui.Px(120)).H(ui.Px(80)).Bg(ui.RGBA(0.2, 0.4, 0.8, 1)).
				OnHover(func(h bool) {
					if h {
						if enters != nil {
							enters.Add(1)
						}
					} else {
						if leaves != nil {
							leaves.Add(1)
						}
					}
				}).
				OnClick(func(*ui.InputEvent) {
					if clicks != nil {
						clicks.Add(1)
					}
				})
		}, OffscreenViewOptions{
			Backend: "software",
			Width:   120,
			Height:  80,
			Scale:   1,
		})
		ov.Render()
		return ov
	}

	ov0 := makeView(&clicks0, &hover0Enters, &hover0Leaves)
	defer ov0.Close()
	ov1 := makeView(nil, &hover1Enters, nil)
	defer ov1.Close()

	// Target 0 at z=0, x=[0..12]; Target 1 at z=0, x=[20..32].
	planar0 := &PlanarSurfaceMap{
		Origin: [3]float64{0, 8, 0}, UAxis: [3]float64{12, 0, 0}, VAxis: [3]float64{0, -8, 0},
		WidthDIP: 120, HeightDIP: 80,
	}
	planar1 := &PlanarSurfaceMap{
		Origin: [3]float64{20, 8, 0}, UAxis: [3]float64{12, 0, 0}, VAxis: [3]float64{0, -8, 0},
		WidthDIP: 120, HeightDIP: 80,
	}

	router := NewSurfaceInputRouter()
	router.Add(ov0, planar0)
	router.Add(ov1, planar1)

	// 1. Press on target 0, then aim ray BEHIND camera (dir +Z away from z=0 plane -> t < 0) and release.
	// Must send PointerCancel (NOT last-valid PointerUp -> clicks0 MUST remain 0!), and clear capture!
	router.RouteRay([3]float64{6, 4, 5}, [3]float64{0, 0, -1}, input.SurfaceEvent{Kind: input.PointerMove})
	router.RouteRay([3]float64{6, 4, 5}, [3]float64{0, 0, -1}, input.SurfaceEvent{Kind: input.PointerDown, Button: 0, Buttons: 1})
	router.RouteRay([3]float64{6, 4, 5}, [3]float64{0, 0, 1}, input.SurfaceEvent{Kind: input.PointerUp, Button: 0, Buttons: 0})
	if clicks0.Load() != 0 {
		t.Fatalf("behind-camera release fired false OnClick: clicks0=%d", clicks0.Load())
	}
	if router.captureIdx != -1 {
		t.Fatalf("expected captureIdx=-1 after behind-camera release, got %d", router.captureIdx)
	}

	// 2. PointerCancel with non-zero Buttons must still release capture.
	router.RouteRay([3]float64{6, 4, 5}, [3]float64{0, 0, -1}, input.SurfaceEvent{Kind: input.PointerDown, Button: 0, Buttons: 1})
	router.RouteRay([3]float64{6, 4, 5}, [3]float64{0, 0, -1}, input.SurfaceEvent{Kind: input.PointerCancel, Buttons: 1})
	if router.captureIdx != -1 {
		t.Fatalf("PointerCancel with non-zero Buttons failed to clear captureIdx: got %d", router.captureIdx)
	}

	// 3. Press on target 0, release over target 1 -> target 0 gets PointerLeave, target 1 gets PointerMove/hover!
	leavesBefore := hover0Leaves.Load()
	enters1Before := hover1Enters.Load()
	router.RouteRay([3]float64{6, 4, 5}, [3]float64{0, 0, -1}, input.SurfaceEvent{Kind: input.PointerMove})
	router.RouteRay([3]float64{6, 4, 5}, [3]float64{0, 0, -1}, input.SurfaceEvent{Kind: input.PointerDown, Button: 0, Buttons: 1})
	router.RouteRay([3]float64{26, 4, 5}, [3]float64{0, 0, -1}, input.SurfaceEvent{Kind: input.PointerUp, Button: 0, Buttons: 0})
	if router.HoveredIndex() != 1 {
		t.Fatalf("expected HoveredIndex=1 after cross-target release, got %d", router.HoveredIndex())
	}
	if hover0Leaves.Load() <= leavesBefore {
		t.Fatalf("expected PointerLeave on target 0 on cross-target release: before=%d after=%d", leavesBefore, hover0Leaves.Load())
	}
	if hover1Enters.Load() <= enters1Before {
		t.Fatalf("expected PointerMove/hover enter on target 1 on cross-target release: before=%d after=%d", enters1Before, hover1Enters.Load())
	}
}
