package rt

import (
	"context"
	"errors"
	"image"
	"image/color"
	"sync/atomic"
	"testing"
	"time"

	"ekesti.dev/etch/gfx/geom"
	"ekesti.dev/etch/internal/gfx/gpu"
	"ekesti.dev/etch/internal/gfx/scene"
	"ekesti.dev/etch/internal/os/content"
	"ekesti.dev/etch/internal/os/driver"
	"ekesti.dev/etch/internal/os/input"
)

type snapshotTestEmbeddedView struct {
	rtTestEmbeddedView
	snap input.NativeViewSnapshotter
}

func (v *snapshotTestEmbeddedView) Snapshotter() input.NativeViewSnapshotter {
	return v.snap
}

type noReadbackMetalRenderer struct {
	renders int
}

func (r *noReadbackMetalRenderer) Caps() gpu.Caps {
	return gpu.Caps{Backend: gpu.BackendMetal}
}
func (r *noReadbackMetalRenderer) Resize(int, int, float32) error { return nil }
func (r *noReadbackMetalRenderer) BufferAge() uint32              { return 1 }
func (r *noReadbackMetalRenderer) Render(*scene.GPUScene, *gpu.RDGPlan, gpu.Resources) (gpu.FrameStats, error) {
	r.renders++
	return gpu.FrameStats{}, nil
}
func (r *noReadbackMetalRenderer) Present() error                 { return nil }
func (r *noReadbackMetalRenderer) SetResidency(gpu.ResidencyTier) {}
func (r *noReadbackMetalRenderer) Destroy()                       {}

func solidNRGBA(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func pixelAt(pix []byte, stride, x, y int) [4]uint8 {
	off := y*stride + x*4
	return [4]uint8{pix[off], pix[off+1], pix[off+2], pix[off+3]}
}

func TestCompositeNativeViewSnapshotsBilinearClipRadiiOpacityAndDstOver(t *testing.T) {
	const w, h = 100, 80
	stride := w * 4
	dst := make([]byte, w*h*4)

	// Fill entire canvas with opaque dark blue chrome, then punch a transparent
	// hole at (10,10,60,50), draw an opaque red overlay badge at (10,10,15,15),
	// and draw a 50%-alpha premultiplied red tint at (30,10,15,15).
	for y := range h {
		for x := range w {
			off := y*stride + x*4
			if x >= 10 && x < 70 && y >= 10 && y < 60 {
				if x < 25 && y < 25 {
					dst[off+0], dst[off+1], dst[off+2], dst[off+3] = 255, 0, 0, 255
				} else if x >= 30 && x < 45 && y < 25 {
					// Premultiplied red with alpha=128 (~50.2%)
					dst[off+0], dst[off+1], dst[off+2], dst[off+3] = 128, 0, 0, 128
				}
				continue
			}
			dst[off+0], dst[off+1], dst[off+2], dst[off+3] = 10, 20, 180, 255
		}
	}

	// Back layer: solid cyan covering full hole (10,10,60,50).
	backImg := solidNRGBA(4, 4, color.NRGBA{R: 0, G: 200, B: 220, A: 255})

	// Front layer: 2x2 image with top-left bright green and bottom-right white,
	// placed at (10,10,60,50) with Clip=(10,10,50,50), Radii=10, Opacity=1,
	// using a SubImage with non-zero origin to exercise origin offset handling.
	frontSheet := image.NewRGBA(image.Rect(0, 0, 6, 6))
	for y := 2; y < 4; y++ {
		for x := 2; x < 4; x++ {
			c := color.RGBA{R: 0, G: 240, B: 40, A: 255}
			if x == 3 && y == 3 {
				c = color.RGBA{R: 255, G: 255, B: 255, A: 255}
			}
			frontSheet.SetRGBA(x, y, c)
		}
	}
	frontSub := frontSheet.SubImage(image.Rect(2, 2, 4, 4))

	layers := []NativeViewSnapshotLayer{
		{
			Placement: driver.ViewPlacement{
				Frame:   geom.RectF{X: 10, Y: 10, W: 60, H: 50},
				Clip:    geom.RectF{X: 10, Y: 10, W: 60, H: 50},
				Opacity: 1,
			},
			Image: backImg,
		},
		{
			Placement: driver.ViewPlacement{
				Frame:   geom.RectF{X: 10, Y: 10, W: 60, H: 50},
				Clip:    geom.RectF{X: 10, Y: 10, W: 50, H: 50},
				Radii:   [4]float64{10, 10, 10, 10},
				Opacity: 1,
			},
			Image: frontSub,
		},
	}

	CompositeNativeViewSnapshots(dst, stride, w, h, 1, layers)

	// 1. Outside hole: opaque blue chrome untouched.
	if got := pixelAt(dst, stride, 2, 2); got != ([4]uint8{10, 20, 180, 255}) {
		t.Fatalf("chrome pixel = %v, want [10 20 180 255]", got)
	}
	// 2. Opaque red overlay inside hole stays completely on top.
	if got := pixelAt(dst, stride, 18, 18); got != ([4]uint8{255, 0, 0, 255}) {
		t.Fatalf("opaque overlay pixel = %v, want [255 0 0 255]", got)
	}
	// 3. Semi-transparent red overlay (128,0,0,128) over bright green front layer:
	// DstOver => R ~ 128, G ~ 240*(127/255) = 120, A = 255.
	blendPx := pixelAt(dst, stride, 36, 15)
	if blendPx[0] < 120 || blendPx[0] > 140 || blendPx[1] < 105 || blendPx[1] > 135 || blendPx[3] != 255 {
		t.Fatalf("translucent overlay DstOver pixel = %v, want ~[128 120 20 255]", blendPx)
	}
	// 4. Interior of front layer (top-left quadrant): green from front layer on top of cyan back layer.
	if got := pixelAt(dst, stride, 20, 35); got[1] < 220 || got[2] > 80 || got[3] != 255 {
		t.Fatalf("front interior pixel = %v, want green", got)
	}
	// 5. Right strip x=65 (outside front layer's Clip X+W=60, inside back layer's Clip X+W=70):
	// should reveal back layer's cyan!
	if got := pixelAt(dst, stride, 65, 35); got != ([4]uint8{0, 200, 220, 255}) {
		t.Fatalf("clipped strip pixel = %v, want back cyan [0 200 220 255]", got)
	}
	// 6. Outer corner of front layer's rounded radius (11, 58) is outside R=10 corner SDF,
	// so it falls through to back cyan layer.
	if got := pixelAt(dst, stride, 11, 58); got != ([4]uint8{0, 200, 220, 255}) {
		t.Fatalf("rounded corner exterior pixel = %v, want back cyan [0 200 220 255]", got)
	}

	// 7. Opacity=0.5 over transparent buffer scales premultiplied alpha and RGB by 0.5.
	dstOp := make([]byte, 20*20*4)
	CompositeNativeViewSnapshots(dstOp, 20*4, 20, 20, 1, []NativeViewSnapshotLayer{{
		Placement: driver.ViewPlacement{
			Frame:   geom.RectF{X: 0, Y: 0, W: 20, H: 20},
			Clip:    geom.RectF{X: 0, Y: 0, W: 20, H: 20},
			Opacity: 0.5,
		},
		Image: solidNRGBA(4, 4, color.NRGBA{R: 200, G: 100, B: 0, A: 255}),
	}})
	opPx := pixelAt(dstOp, 20*4, 10, 10)
	if opPx[0] < 96 || opPx[0] > 104 || opPx[1] < 48 || opPx[1] > 52 || opPx[3] < 125 || opPx[3] > 130 {
		t.Fatalf("half-opacity pixel = %v, want ~[100 50 0 128]", opPx)
	}
}

func TestCaptureRGBAFallbackOnNoReadbackGPURenderer(t *testing.T) {
	gpuR := &noReadbackMetalRenderer{}
	surf := NewSurface(gpuR, 160, 120, 1)
	surf.AttachConn(&content.Conn{
		Host:       &orderedOpHost{},
		PlaceViews: func([]driver.ViewPlacement) {},
	})

	var snapCalls atomic.Int32
	ev := &snapshotTestEmbeddedView{
		snap: func(ctx context.Context) (image.Image, error) {
			snapCalls.Add(1)
			return solidNRGBA(16, 16, color.NRGBA{R: 0, G: 230, B: 60, A: 255}), nil
		},
	}

	enc := NewEncoder()
	txn := surf.BeginScene()
	txn.Gen = 1
	txn.LayoutWidth, txn.LayoutHeight, txn.Scale = 160, 120, 1
	txn.Opaque = true
	txn.ClearColor = [4]float32{0, 0, 0.8, 1}
	txn.HasClearState = true
	txn.FullReplace = true
	txn.FullDamage = true
	enc.BeginScene(txn, true)

	// Background chrome (opaque blue).
	enc.FillRect(geom.RectF{X: 0, Y: 0, W: 160, H: 120}, [4]float32{}, [4]float32{0.05, 0.1, 0.8, 1}, 0, scene.KindRect, scene.BucketUnified)
	// Punch a transparent hole at (20, 20, 100, 80) for the embedded view.
	hole := geom.RectF{X: 20, Y: 20, W: 100, H: 80}
	enc.PushLayer(scene.LayerOp{Kind: scene.LayerOpPush, Blend: scene.BlendDstIn, Opacity: 1, Bounds: hole})
	enc.PopLayer()
	enc.AddNativeView(NativeViewDesc{
		NodeID:        1,
		NodeGen:       1,
		View:          ev,
		ContentBox:    hole,
		StaticOpacity: 1,
	})
	// Opaque red floating badge drawn ON TOP of the top-left of the NativeView.
	enc.FillRect(geom.RectF{X: 20, Y: 20, W: 30, H: 25}, [4]float32{}, [4]float32{1, 0, 0, 1}, 0, scene.KindRect, scene.BucketUnified)

	enc.CommitSegment(1, 0, 0, false, false, nil)
	enc.EndScene()
	surf.CommitScene(txn)

	if _, err := surf.StepFrame(0, 1*time.Millisecond); err != nil {
		t.Fatalf("StepFrame: %v", err)
	}
	if gpuR.renders == 0 {
		t.Fatal("expected mock Metal renderer to render live frame")
	}

	rgba, stride, w, h, scale, backend, seq, err := surf.CaptureRGBA(context.Background(), "", 0)
	if err != nil {
		t.Fatalf("CaptureRGBA: %v", err)
	}
	if w != 160 || h != 120 || scale != 1 || backend != "software" || seq == 0 {
		t.Fatalf("CaptureRGBA metadata = (%dx%d scale=%v backend=%q seq=%d)", w, h, scale, backend, seq)
	}
	if snapCalls.Load() != 1 {
		t.Fatalf("snapshotter calls = %d, want 1", snapCalls.Load())
	}

	// Blue chrome outside hole.
	chrome := pixelAt(rgba, stride, 5, 5)
	if chrome[2] < 190 || chrome[0] > 30 || chrome[3] != 255 {
		t.Fatalf("chrome pixel = %v, want blue", chrome)
	}
	// Green snapshot visible through punched hole.
	viewPx := pixelAt(rgba, stride, 80, 60)
	if viewPx[1] < 220 || viewPx[0] > 10 || viewPx[3] != 255 {
		t.Fatalf("native view pixel = %v, want green snapshot", viewPx)
	}
	// Red overlay badge stays on top of the green snapshot.
	badgePx := pixelAt(rgba, stride, 30, 30)
	if badgePx[0] < 245 || badgePx[1] > 10 || badgePx[3] != 255 {
		t.Fatalf("overlay badge pixel = %v, want red on top", badgePx)
	}
}

func TestCaptureNativeViewSnapshotsTimeoutAndErrorResilience(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	p := driver.ViewPlacement{
		Frame:   geom.RectF{X: 0, Y: 0, W: 10, H: 10},
		Clip:    geom.RectF{X: 0, Y: 0, W: 10, H: 10},
		Opacity: 1,
	}
	goodImg := solidNRGBA(4, 4, color.NRGBA{R: 12, G: 34, B: 56, A: 255})
	targets := []NativeViewSnapshotTarget{
		{
			Placement: p,
			Snapshotter: func(context.Context) (image.Image, error) {
				return nil, errors.New("boom")
			},
		},
		{
			Placement: p,
			Snapshotter: func(context.Context) (image.Image, error) {
				return goodImg, nil
			},
		},
		{
			Placement: p,
			Snapshotter: func(c context.Context) (image.Image, error) {
				<-c.Done()
				return nil, c.Err()
			},
		},
	}

	start := time.Now()
	layers := CaptureNativeViewSnapshots(ctx, targets)
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("CaptureNativeViewSnapshots took %v, expected bounded ctx timeout", elapsed)
	}
	if len(layers) != 1 || layers[0].Image != goodImg {
		t.Fatalf("layers = %+v, want 1 surviving good layer", layers)
	}
}
