// Package geom defines pure-Go 2D geometry primitives shared across Etch tiers.
package geom

// Point is a 2D point in DIPs.
type Point struct{ X, Y float64 }

// Size is a 2D extent in DIPs.
type Size struct{ W, H float64 }

// Insets represents edge padding or margins in DIPs.
type Insets struct {
	Top    float64 `json:"top"`
	Right  float64 `json:"right"`
	Bottom float64 `json:"bottom"`
	Left   float64 `json:"left"`
}

// RectF is a rectangle in DIPs with fractional coordinates.
type RectF struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// Contains reports whether the point is inside r.
func (r RectF) Contains(x, y float64) bool {
	return x >= r.X && y >= r.Y && x < r.X+r.W && y < r.Y+r.H
}

// Empty reports whether r has non-positive width or height.
func (r RectF) Empty() bool {
	return r.W <= 0 || r.H <= 0
}

// Center returns the midpoint of r.
func (r RectF) Center() Point {
	return Point{X: r.X + r.W*0.5, Y: r.Y + r.H*0.5}
}

// Inset shrinks r by in, clamping width and height at zero.
func (r RectF) Inset(in Insets) RectF {
	w := r.W - in.Left - in.Right
	if w < 0 {
		w = 0
	}
	h := r.H - in.Top - in.Bottom
	if h < 0 {
		h = 0
	}
	return RectF{X: r.X + in.Left, Y: r.Y + in.Top, W: w, H: h}
}

// Intersect returns the overlapping rectangle between r and other, or an empty
// RectF if they do not overlap.
func (r RectF) Intersect(other RectF) RectF {
	if r.Empty() || other.Empty() {
		return RectF{}
	}
	x0 := max(r.X, other.X)
	y0 := max(r.Y, other.Y)
	x1 := min(r.X+r.W, other.X+other.W)
	y1 := min(r.Y+r.H, other.Y+other.H)
	if x1 <= x0 || y1 <= y0 {
		return RectF{}
	}
	return RectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// Union returns the smallest rectangle containing both r and other.
// If either rectangle is empty, the other is returned.
func (r RectF) Union(other RectF) RectF {
	if r.Empty() {
		return other
	}
	if other.Empty() {
		return r
	}
	x0 := min(r.X, other.X)
	y0 := min(r.Y, other.Y)
	x1 := max(r.X+r.W, other.X+other.W)
	y1 := max(r.Y+r.H, other.Y+other.H)
	return RectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// Offset translates r by (dx, dy).
func (r RectF) Offset(dx, dy float64) RectF {
	return RectF{X: r.X + dx, Y: r.Y + dy, W: r.W, H: r.H}
}
