package scene

import (
	"math"
	"testing"

	"ekesti.dev/etch/gfx/geom"
)

func TestTransform3DProjectUnprojectRoundTrip(t *testing.T) {
	t.Parallel()
	// Pivot around (100, 80) with perspective(600) and rotateY(35deg) * rotateX(-15deg).
	m := Translate3DMat4(100, 80, 0)
	m = MulMat4(m, PerspectiveMat4(600))
	m = MulMat4(m, RotateYMat4(35*math.Pi/180))
	m = MulMat4(m, RotateXMat4(-15*math.Pi/180))
	m = MulMat4(m, Translate3DMat4(-50, -40, 0))

	gpu := TransformGPUFromMat4(m, 1, false)
	if gpu.IsPersp == 0 || gpu.FrontFacing == 0 {
		t.Fatalf("expected front-facing perspective homography, got IsPersp=%d FrontFacing=%d", gpu.IsPersp, gpu.FrontFacing)
	}

	for _, pt := range [][2]float32{{0, 0}, {50, 40}, {100, 80}, {12.5, 67.25}} {
		wx, wy, w, ok := ProjectPointH(gpu, pt[0], pt[1])
		if !ok || w <= nearWMin {
			t.Fatalf("ProjectPointH(%v) failed: w=%v ok=%v", pt, w, ok)
		}
		lx, ly, okU := UnprojectPoint(gpu, wx, wy)
		if !okU {
			t.Fatalf("UnprojectPoint(%v -> %v, %v) failed", pt, wx, wy)
		}
		if math.Abs(float64(lx-pt[0])) > 1e-3 || math.Abs(float64(ly-pt[1])) > 1e-3 {
			t.Fatalf("round-trip mismatch for %v: got (%v, %v)", pt, lx, ly)
		}
	}
}

func TestTransform3DProjectRectNearPlaneClipping(t *testing.T) {
	t.Parallel()
	// Strong perspective rotated so left edge sits in front of near plane and right edge crosses behind w=0.
	m := Translate3DMat4(200, 150, 0)
	m = MulMat4(m, PerspectiveMat4(100))
	m = MulMat4(m, RotateYMat4(-80*math.Pi/180))
	m = MulMat4(m, Translate3DMat4(-150, -50, 0))

	bounds, ok := ProjectRect(m, geom.RectF{X: 0, Y: 0, W: 300, H: 100})
	if !ok {
		t.Fatal("expected partially-in-front rect to yield valid near-clipped bounds")
	}
	if math.IsNaN(float64(bounds.W)) || math.IsInf(float64(bounds.W), 0) || bounds.W <= 0 || bounds.H <= 0 {
		t.Fatalf("unexpected non-finite or empty clipped bounds: %+v", bounds)
	}

	// Entirely behind near plane -> rejected cleanly.
	behind := Translate3DMat4(0, 0, 200)
	behind = MulMat4(PerspectiveMat4(100), behind)
	if _, okBehind := ProjectRect(behind, geom.RectF{X: 0, Y: 0, W: 50, H: 50}); okBehind {
		t.Fatal("expected behind-camera quad to be rejected")
	}
}

func TestTransformGPUFrom2DReflectionAndBackfaceCull(t *testing.T) {
	t.Parallel()
	// Horizontal 2D reflection around x = 12 (e.g. RTL icon mirror / SVG scale(-1 1)).
	flipX := Transform2D{-1, 0, 0, 1, 24, 0}
	gpuX := TransformGPUFrom2D(flipX, 1, false)
	if gpuX.FrontFacing != 1 {
		t.Fatalf("2D horizontal reflection FrontFacing = %d, want 1", gpuX.FrontFacing)
	}
	if gpuX.IsAxisAligned != 0 {
		t.Fatalf("2D horizontal reflection IsAxisAligned = %d, want 0", gpuX.IsAxisAligned)
	}

	// Vertical 2D reflection around y = 12.
	flipY := Transform2D{1, 0, 0, -1, 0, 24}
	gpuY := TransformGPUFrom2D(flipY, 1, false)
	if gpuY.FrontFacing != 1 {
		t.Fatalf("2D vertical reflection FrontFacing = %d, want 1", gpuY.FrontFacing)
	}

	// ProjectRectH and TransformRect must yield positive W/H with mirrored coordinates.
	src := geom.RectF{X: 2, Y: 3, W: 8, H: 10}
	wantX := geom.RectF{X: 14, Y: 3, W: 8, H: 10}
	if got, ok := ProjectRectH(gpuX, src); !ok || math.Abs(got.X-wantX.X) > 1e-4 || math.Abs(got.Y-wantX.Y) > 1e-4 || math.Abs(got.W-wantX.W) > 1e-4 || math.Abs(got.H-wantX.H) > 1e-4 {
		t.Fatalf("ProjectRectH(flipX, %+v) = (%+v, %v), want %+v", src, got, ok, wantX)
	}
	if got := TransformRect(flipX, src); math.Abs(got.X-wantX.X) > 1e-4 || math.Abs(got.Y-wantX.Y) > 1e-4 || math.Abs(got.W-wantX.W) > 1e-4 || math.Abs(got.H-wantX.H) > 1e-4 {
		t.Fatalf("TransformRect(flipX, %+v) = %+v, want %+v", src, got, wantX)
	}
	if lx, ly, ok := UnprojectPoint(gpuX, 18, 7); !ok || math.Abs(float64(lx-6)) > 1e-4 || math.Abs(float64(ly-7)) > 1e-4 {
		t.Fatalf("UnprojectPoint(flipX, 18, 7) = (%v, %v, %v), want (6, 7, true)", lx, ly, ok)
	}

	// Mat4 negative scale must also keep IsAxisAligned=0 and respect backfaceCull.
	gpuMatFlip := TransformGPUFromMat4(Scale3DMat4(-1, 1, 1), 1, false)
	if gpuMatFlip.FrontFacing != 1 || gpuMatFlip.IsAxisAligned != 0 {
		t.Fatalf("Mat4 flip without backfaceCull: FrontFacing=%d IsAxisAligned=%d, want 1, 0", gpuMatFlip.FrontFacing, gpuMatFlip.IsAxisAligned)
	}

	// 3D backface-culled rotation (180 deg around Y) must still report FrontFacing=0.
	mBack := MulMat4(PerspectiveMat4(600), RotateYMat4(math.Pi))
	if gpuBack := TransformGPUFromMat4(mBack, 1, true); gpuBack.FrontFacing != 0 {
		t.Fatalf("3D backface-culled 180deg RotateY FrontFacing = %d, want 0", gpuBack.FrontFacing)
	}
}

// Verifies GFX-03: TransformGPUFromMat4 sets IsPersp=1 when h22 != 1 (even with h20==h21==0),
// so shaders and CPU unprojection divide by InvH[2].w instead of dropping the 1/h22 scale.
func TestTransformGPUFromMat4UniformWScaleSetsIsPersp(t *testing.T) {
	t.Parallel()
	m := IdentityMat4()
	m[12] = 40 // tx in homogeneous space -> 20 DIP after /w
	m[13] = 20 // ty in homogeneous space -> 10 DIP after /w
	m[15] = 2  // h22 == 2 != 1, h20 == h21 == 0

	g := TransformGPUFromMat4(m, 1, false)
	if g.IsPersp != 1 {
		t.Fatalf("h22=2: IsPersp = %d, want 1", g.IsPersp)
	}
	if g.IsAxisAligned != 0 {
		t.Fatalf("h22=2: IsAxisAligned = %d, want 0", g.IsAxisAligned)
	}
	for _, pt := range [][2]float32{{0, 0}, {12, 34}, {100, 60}} {
		wx, wy, w, ok := ProjectPointH(g, pt[0], pt[1])
		if !ok || math.Abs(float64(w-2)) > 1e-5 {
			t.Fatalf("ProjectPointH(%v): w=%v ok=%v, want w=2 ok=true", pt, w, ok)
		}
		lx, ly, okU := UnprojectPoint(g, wx, wy)
		if !okU || math.Abs(float64(lx-pt[0])) > 1e-4 || math.Abs(float64(ly-pt[1])) > 1e-4 {
			t.Fatalf("UnprojectPoint round-trip for %v via (%v,%v) got (%v,%v,ok=%v)", pt, wx, wy, lx, ly, okU)
		}
	}
}
