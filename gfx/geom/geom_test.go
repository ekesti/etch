package geom

import (
	"encoding/json/v2"
	"math"
	"testing"
)

func TestRectFAlgebra(t *testing.T) {
	r := RectF{X: 10, Y: 20, W: 100, H: 60}
	if r.Empty() {
		t.Fatal("non-empty rect reported empty")
	}
	if !(RectF{X: 1, Y: 2, W: 0, H: 10}).Empty() || !(RectF{X: 1, Y: 2, W: 10, H: -1}).Empty() {
		t.Fatal("empty rect not reported empty")
	}
	if got := r.Center(); got != (Point{X: 60, Y: 50}) {
		t.Fatalf("Center = %+v, want {60 50}", got)
	}
	if got := r.Inset(Insets{Top: 5, Right: 10, Bottom: 15, Left: 20}); got != (RectF{X: 30, Y: 25, W: 70, H: 40}) {
		t.Fatalf("Inset = %+v", got)
	}
	if got := r.Inset(Insets{Left: 80, Right: 80}); got.W != 0 {
		t.Fatalf("over-inset width = %v, want 0", got.W)
	}
	if got := r.Offset(-5, 10); got != (RectF{X: 5, Y: 30, W: 100, H: 60}) {
		t.Fatalf("Offset = %+v", got)
	}
	other := RectF{X: 50, Y: 40, W: 100, H: 100}
	if got := r.Intersect(other); got != (RectF{X: 50, Y: 40, W: 60, H: 40}) {
		t.Fatalf("Intersect = %+v", got)
	}
	if got := r.Intersect(RectF{X: 200, Y: 200, W: 10, H: 10}); !got.Empty() {
		t.Fatalf("disjoint Intersect = %+v, want empty", got)
	}
	if got := r.Union(other); got != (RectF{X: 10, Y: 20, W: 140, H: 120}) {
		t.Fatalf("Union = %+v", got)
	}
	if got := (RectF{}).Union(r); got != r {
		t.Fatalf("empty Union = %+v, want %+v", got, r)
	}
}

func TestRectFJSONTags(t *testing.T) {
	in := RectF{X: 12.5, Y: 24, W: 160, H: 44}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	want := `{"x":12.5,"y":24,"w":160,"h":44}`
	if string(raw) != want {
		t.Fatalf("json.Marshal(RectF) = %s, want %s", raw, want)
	}
	var out RectF
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if out != in {
		t.Fatalf("round-trip RectF = %+v, want %+v", out, in)
	}
}

func TestTransform2D(t *testing.T) {
	id := Identity()
	if !id.IsAxisAligned() || !id.IsUnitTranslation() {
		t.Fatal("Identity flags wrong")
	}
	tr := Translate(10, 20).Mul(Scale(2, 3))
	x, y := tr.Apply(4, 5)
	if math.Abs(float64(x-18)) > 1e-5 || math.Abs(float64(y-35)) > 1e-5 {
		t.Fatalf("Apply = (%v, %v), want (18, 35)", x, y)
	}
	if !tr.IsAxisAligned() || tr.IsUnitTranslation() {
		t.Fatal("Translate*Scale flags wrong")
	}
	rot := Rotate(math.Pi / 2)
	rx, ry := rot.Apply(1, 0)
	if math.Abs(float64(rx)) > 1e-5 || math.Abs(float64(ry-1)) > 1e-5 {
		t.Fatalf("Rotate(pi/2).Apply(1,0) = (%v, %v), want (0, 1)", rx, ry)
	}
	if rot.IsAxisAligned() {
		t.Fatal("Rotate(pi/2) should not be axis-aligned")
	}
	inv, ok := tr.Mul(rot).Invert()
	if !ok {
		t.Fatal("expected invertible transform")
	}
	roundTrip := tr.Mul(rot).Mul(inv)
	for i, want := range Identity() {
		if math.Abs(float64(roundTrip[i]-want)) > 1e-4 {
			t.Fatalf("roundTrip[%d] = %v, want %v", i, roundTrip[i], want)
		}
	}
	if _, ok := (Transform2D{0, 0, 0, 0, 1, 1}).Invert(); ok {
		t.Fatal("singular transform inverted")
	}
}
