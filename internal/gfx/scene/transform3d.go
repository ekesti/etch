package scene

import (
	"math"
	"structs"

	"ekesti.dev/etch/gfx/geom"
)

const nearWMin = float32(1e-3)

// TransformGPU is the unified 112-byte pointer-free 2D/3D GPU transform record
// storing row-major 3x4 H, planar z=0 inverse homography InvH, and flags.
type TransformGPU struct {
	_             structs.HostLayout
	H             [3][4]float32 // 48 B: planar z=0 mapping (H[2] encodes perspective w row)
	InvH          [3][4]float32 // 48 B: inverse planar homography (zeroed when singular)
	IsPersp       uint32        //  4 B: non-zero when H[2][0] != 0 || H[2][1] != 0 || |H[2][2] - 1| > 1e-6
	IsAxisAligned uint32        //  4 B: non-zero for pure scale/translate 2D transforms
	InvScaleMax   float32       //  4 B: inverse max local-to-DIP scale for AA / Early-Break
	FrontFacing   uint32        //  4 B: 1 when visible (always 1 for 2D; for 3D, det > 0 or !backfaceCull)
}

// TransformGPUFrom2D builds a 112-byte TransformGPU from an affine Transform2D.
// When snap is true and t is axis-aligned, translation is rounded to device pixels.
func TransformGPUFrom2D(t Transform2D, scale float32, snap bool) TransformGPU {
	tx, ty := t[4], t[5]
	aa := IsAxisAligned(t)
	if snap && aa && scale > 0 {
		invS := 1.0 / scale
		tx = float32(math.Round(float64(tx*scale))) * invS
		ty = float32(math.Round(float64(ty*scale))) * invS
	}
	sx := float32(math.Hypot(float64(t[0]), float64(t[1])))
	sy := float32(math.Hypot(float64(t[2]), float64(t[3])))
	maxS := max(sx, sy)
	invScale := float32(1.0)
	if maxS > 1e-6 {
		invScale = 1.0 / maxS
	}
	det := t[0]*t[3] - t[1]*t[2]
	out := TransformGPU{
		H: [3][4]float32{
			{t[0], t[2], 0, tx},
			{t[1], t[3], 0, ty},
			{0, 0, 0, 1},
		},
		IsAxisAligned: boolU32(aa),
		InvScaleMax:   invScale,
		FrontFacing:   1,
	}
	if math.Abs(float64(det)) > 1e-12 {
		invDet := 1.0 / det
		a, b, c, d := t[0], t[1], t[2], t[3]
		out.InvH = [3][4]float32{
			{d * invDet, -c * invDet, 0, (c*ty - d*tx) * invDet},
			{-b * invDet, a * invDet, 0, (b*tx - a*ty) * invDet},
			{0, 0, 0, 1},
		}
	}
	return out
}

// TransformGPUFromMat4 builds a 112-byte TransformGPU from a column-major 4x4 DIP matrix.
func TransformGPUFromMat4(m [16]float32, scale float32, backfaceCull bool) TransformGPU {
	h00, h01, h02 := m[0], m[4], m[12]
	h10, h11, h12 := m[1], m[5], m[13]
	h20, h21, h22 := m[3], m[7], m[15]

	c00 := h11*h22 - h12*h21
	c01 := h12*h20 - h10*h22
	c02 := h10*h21 - h11*h20
	det := h00*c00 + h01*c01 + h02*c02

	isPersp := h20 != 0 || h21 != 0 || math.Abs(float64(h22-1)) > 1e-6
	aa := !isPersp && math.Abs(float64(h01)) <= 1e-6 && math.Abs(float64(h10)) <= 1e-6 && h00 >= 0 && h11 >= 0
	wRef := h22
	if math.Abs(float64(wRef)) < float64(nearWMin) {
		wRef = 1
	}
	sx := float32(math.Hypot(float64(h00), float64(h10))) / float32(math.Abs(float64(wRef)))
	sy := float32(math.Hypot(float64(h01), float64(h11))) / float32(math.Abs(float64(wRef)))
	invScale := float32(1.0)
	if ms := max(sx, sy); ms > 1e-6 {
		invScale = 1.0 / ms
	}
	_ = scale

	front := true
	if backfaceCull {
		front = det > 0
	}
	out := TransformGPU{
		H: [3][4]float32{
			{h00, h01, 0, h02},
			{h10, h11, 0, h12},
			{h20, h21, 0, h22},
		},
		IsPersp:       boolU32(isPersp),
		IsAxisAligned: boolU32(aa),
		InvScaleMax:   invScale,
		FrontFacing:   boolU32(front),
	}
	if math.Abs(float64(det)) <= 1e-12 {
		return out
	}
	invDet := 1.0 / det
	c10 := h02*h21 - h01*h22
	c11 := h00*h22 - h02*h20
	c12 := h01*h20 - h00*h21
	c20 := h01*h12 - h02*h11
	c21 := h02*h10 - h00*h12
	c22 := h00*h11 - h01*h10
	out.InvH = [3][4]float32{
		{c00 * invDet, c10 * invDet, 0, c20 * invDet},
		{c01 * invDet, c11 * invDet, 0, c21 * invDet},
		{c02 * invDet, c12 * invDet, 0, c22 * invDet},
	}
	return out
}

func boolU32(b bool) uint32 {
	if b {
		return 1
	}
	return 0
}

// IdentityMat4 returns the 4x4 column-major identity matrix.
func IdentityMat4() [16]float32 {
	return [16]float32{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1}
}

// FromTransform2D lifts an affine 2D transform into a 4x4 column-major matrix.
func FromTransform2D(t Transform2D) [16]float32 {
	return [16]float32{
		t[0], t[1], 0, 0,
		t[2], t[3], 0, 0,
		0, 0, 1, 0,
		t[4], t[5], 0, 1,
	}
}

// Translate3DMat4 returns a 3D translation matrix in DIPs.
func Translate3DMat4(tx, ty, tz float32) [16]float32 {
	return [16]float32{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, tx, ty, tz, 1}
}

// Scale3DMat4 returns a 3D scale matrix.
func Scale3DMat4(sx, sy, sz float32) [16]float32 {
	return [16]float32{sx, 0, 0, 0, 0, sy, 0, 0, 0, 0, sz, 0, 0, 0, 0, 1}
}

// PerspectiveMat4 returns a CSS-compatible perspective projection matrix (w' = 1 - z/d).
func PerspectiveMat4(d float32) [16]float32 {
	if d <= 0 {
		return IdentityMat4()
	}
	return [16]float32{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, -1.0 / d, 0, 0, 0, 1}
}

// RotateXMat4 returns a 4x4 rotation matrix around the X axis (radians).
func RotateXMat4(rad float32) [16]float32 {
	c, s := float32(math.Cos(float64(rad))), float32(math.Sin(float64(rad)))
	return [16]float32{1, 0, 0, 0, 0, c, s, 0, 0, -s, c, 0, 0, 0, 0, 1}
}

// RotateYMat4 returns a 4x4 rotation matrix around the Y axis (radians).
func RotateYMat4(rad float32) [16]float32 {
	c, s := float32(math.Cos(float64(rad))), float32(math.Sin(float64(rad)))
	return [16]float32{c, 0, -s, 0, 0, 1, 0, 0, s, 0, c, 0, 0, 0, 0, 1}
}

// RotateZMat4 returns a 4x4 rotation matrix around the Z axis (radians).
func RotateZMat4(rad float32) [16]float32 {
	c, s := float32(math.Cos(float64(rad))), float32(math.Sin(float64(rad)))
	return [16]float32{c, s, 0, 0, -s, c, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1}
}

// MulMat4 returns column-major product a * b.
func MulMat4(a, b [16]float32) [16]float32 {
	var out [16]float32
	for col := range 4 {
		c := col * 4
		b0, b1, b2, b3 := b[c+0], b[c+1], b[c+2], b[c+3]
		out[c+0] = a[0]*b0 + a[4]*b1 + a[8]*b2 + a[12]*b3
		out[c+1] = a[1]*b0 + a[5]*b1 + a[9]*b2 + a[13]*b3
		out[c+2] = a[2]*b0 + a[6]*b1 + a[10]*b2 + a[14]*b3
		out[c+3] = a[3]*b0 + a[7]*b1 + a[11]*b2 + a[15]*b3
	}
	return out
}

// ProjectPointH projects local DIP (x, y) through t.H, returning world DIP (px, py) and w.
func ProjectPointH(t TransformGPU, x, y float32) (px, py, w float32, ok bool) {
	cx := t.H[0][0]*x + t.H[0][1]*y + t.H[0][3]
	cy := t.H[1][0]*x + t.H[1][1]*y + t.H[1][3]
	w = t.H[2][0]*x + t.H[2][1]*y + t.H[2][3]
	if w <= nearWMin {
		return 0, 0, w, false
	}
	invW := 1.0 / w
	return cx * invW, cy * invW, w, true
}

// ProjectPoint projects local DIP (x, y, 0, 1) through column-major m.
func ProjectPoint(m [16]float32, x, y float32) (px, py, w float32, ok bool) {
	cx := m[0]*x + m[4]*y + m[12]
	cy := m[1]*x + m[5]*y + m[13]
	w = m[3]*x + m[7]*y + m[15]
	if w <= nearWMin {
		return 0, 0, w, false
	}
	invW := 1.0 / w
	return cx * invW, cy * invW, w, true
}

// ProjectRectH projects local DIP rect r through t.H with near-plane clipping (w >= nearWMin).
func ProjectRectH(t TransformGPU, r geom.RectF) (geom.RectF, bool) {
	if r.W <= 0 || r.H <= 0 {
		return geom.RectF{}, false
	}
	if t.IsAxisAligned != 0 && t.IsPersp == 0 {
		x0, y0 := float32(r.X), float32(r.Y)
		x1, y1 := float32(r.X+r.W), float32(r.Y+r.H)
		px0 := t.H[0][0]*x0 + t.H[0][3]
		py0 := t.H[1][1]*y0 + t.H[1][3]
		px1 := t.H[0][0]*x1 + t.H[0][3]
		py1 := t.H[1][1]*y1 + t.H[1][3]
		loX, hiX := min(px0, px1), max(px0, px1)
		loY, hiY := min(py0, py1), max(py0, py1)
		return geom.RectF{X: float64(loX), Y: float64(loY), W: float64(hiX - loX), H: float64(hiY - loY)}, hiX > loX && hiY > loY
	}
	return projectQuad([4]float32{t.H[0][0], t.H[0][1], t.H[0][3], 0},
		[4]float32{t.H[1][0], t.H[1][1], t.H[1][3], 0},
		[4]float32{t.H[2][0], t.H[2][1], t.H[2][3], 0}, r)
}

// ProjectRect projects a local DIP rectangle through column-major 4x4 m, clipping at w >= nearWMin.
func ProjectRect(m [16]float32, r geom.RectF) (geom.RectF, bool) {
	if r.W <= 0 || r.H <= 0 {
		return geom.RectF{}, false
	}
	return projectQuad([4]float32{m[0], m[4], m[12], 0},
		[4]float32{m[1], m[5], m[13], 0},
		[4]float32{m[3], m[7], m[15], 0}, r)
}

func projectQuad(rx, ry, rw [4]float32, r geom.RectF) (geom.RectF, bool) {
	x0, y0 := float32(r.X), float32(r.Y)
	x1, y1 := float32(r.X+r.W), float32(r.Y+r.H)
	corners := [4][2]float32{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
	var inPoly [4][3]float32
	for i, c := range corners {
		inPoly[i] = [3]float32{
			rx[0]*c[0] + rx[1]*c[1] + rx[2],
			ry[0]*c[0] + ry[1]*c[1] + ry[2],
			rw[0]*c[0] + rw[1]*c[1] + rw[2],
		}
	}
	var outPoly [8][3]float32
	outN := 0
	prev := inPoly[3]
	prevIn := prev[2] >= nearWMin
	for i := range 4 {
		cur := inPoly[i]
		curIn := cur[2] >= nearWMin
		if curIn != prevIn {
			f := (nearWMin - prev[2]) / (cur[2] - prev[2])
			outPoly[outN] = [3]float32{
				prev[0] + f*(cur[0]-prev[0]),
				prev[1] + f*(cur[1]-prev[1]),
				nearWMin,
			}
			outN++
		}
		if curIn {
			outPoly[outN] = cur
			outN++
		}
		prev, prevIn = cur, curIn
	}
	if outN < 3 {
		return geom.RectF{}, false
	}
	minX, minY := float32(math.Inf(1)), float32(math.Inf(1))
	maxX, maxY := float32(math.Inf(-1)), float32(math.Inf(-1))
	for i := range outN {
		v := outPoly[i]
		invW := 1.0 / v[2]
		px, py := v[0]*invW, v[1]*invW
		if px < minX {
			minX = px
		}
		if py < minY {
			minY = py
		}
		if px > maxX {
			maxX = px
		}
		if py > maxY {
			maxY = py
		}
	}
	if maxX <= minX || maxY <= minY {
		return geom.RectF{}, false
	}
	return geom.RectF{X: float64(minX), Y: float64(minY), W: float64(maxX - minX), H: float64(maxY - minY)}, true
}

// UnprojectPoint maps world DIP (wx, wy) back to layer-local DIP (lx, ly) via t.InvH.
func UnprojectPoint(t TransformGPU, wx, wy float32) (lx, ly float32, ok bool) {
	if t.InvH[2][0] == 0 && t.InvH[2][1] == 0 && t.InvH[2][3] == 0 {
		return 0, 0, false
	}
	hx := t.InvH[0][0]*wx + t.InvH[0][1]*wy + t.InvH[0][3]
	hy := t.InvH[1][0]*wx + t.InvH[1][1]*wy + t.InvH[1][3]
	hw := t.InvH[2][0]*wx + t.InvH[2][1]*wy + t.InvH[2][3]
	if hw <= 1e-9 {
		return 0, 0, false
	}
	invHW := 1.0 / hw
	lx, ly = hx*invHW, hy*invHW
	w := t.H[2][0]*lx + t.H[2][1]*ly + t.H[2][3]
	if w <= nearWMin {
		return 0, 0, false
	}
	return lx, ly, true
}
